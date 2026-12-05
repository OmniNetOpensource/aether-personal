-- 本迁移彻底移除 Subagent，回归单一 Main Agent 架构：清理历史子代理内部消息与步骤，重建不依赖 subagent_id 的 main_work 视图与索引，删除 subagents 表及各表子代理字段。

-- +goose Up
DELETE FROM messages WHERE subagent_id IS NOT NULL;
DELETE FROM steps WHERE subagent_id IS NOT NULL;

CREATE OR REPLACE VIEW main_work AS
SELECT u.id AS user_id
FROM users AS u
CROSS JOIN LATERAL (
    SELECT m.sequence, m.role, m.content, m.generating FROM messages AS m
    WHERE m.user_id = u.id
      AND NOT EXISTS (SELECT 1 FROM steps AS s WHERE m.is_summary AND s.id = m.step_id AND s.purpose = 'hot_compact')
    ORDER BY m.sequence DESC LIMIT 1
) AS latest
WHERE latest.sequence > coalesce(u.main_failed_through_sequence, 0)
    AND (latest.generating OR latest.role <> 'assistant'
        OR (jsonb_typeof(latest.content -> 'tool_calls') = 'array' AND latest.content -> 'tool_calls' <> '[]'::jsonb));

DROP INDEX messages_agent_sequence_idx;
DROP INDEX messages_subagent_sequence_idx;
DROP INDEX messages_summary_idx;
DROP INDEX steps_subagent_unfinished_idx;
DROP INDEX steps_subagent_started_idx;

ALTER TABLE messages
    DROP CONSTRAINT messages_subagent_invisible,
    DROP COLUMN subagent_id;
ALTER TABLE steps DROP COLUMN subagent_id;
DROP TABLE subagents;

CREATE INDEX messages_agent_sequence_idx ON messages (user_id, sequence);
CREATE INDEX messages_summary_idx ON messages (user_id, sequence) WHERE is_summary;

ALTER TABLE user_model_settings DROP COLUMN subagent_model;

-- +goose Down
-- 只恢复结构，不恢复已删除的历史 Subagent 记录。
ALTER TABLE user_model_settings
    ADD COLUMN subagent_model text CHECK (length(subagent_model) BETWEEN 1 AND 160);

DROP INDEX messages_summary_idx;
DROP INDEX messages_agent_sequence_idx;

CREATE TABLE subagents (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    title text NOT NULL CHECK (length(btrim(title)) BETWEEN 1 AND 200),
    status text NOT NULL DEFAULT 'running' CHECK (status IN ('running', 'completed', 'failed', 'cancelled')),
    lease_epoch bigint NOT NULL DEFAULT 0,
    output text,
    error text,
    started_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    parent_step_id uuid REFERENCES steps(id) ON DELETE CASCADE,
    tool_call_id text CHECK (tool_call_id IS NULL OR length(btrim(tool_call_id)) > 0),
    CHECK ((status = 'running') = (finished_at IS NULL)),
    CONSTRAINT subagents_parent_call_pair CHECK ((parent_step_id IS NULL) = (tool_call_id IS NULL))
);
CREATE INDEX subagents_user_idx ON subagents (user_id, id DESC);
CREATE INDEX subagents_running_idx ON subagents (user_id, id) WHERE status = 'running';
CREATE UNIQUE INDEX subagents_parent_call_idx
    ON subagents (parent_step_id, tool_call_id)
    WHERE parent_step_id IS NOT NULL;

ALTER TABLE steps ADD COLUMN subagent_id uuid REFERENCES subagents(id) ON DELETE CASCADE;
ALTER TABLE messages
    ADD COLUMN subagent_id uuid REFERENCES subagents(id) ON DELETE CASCADE,
    ADD CONSTRAINT messages_subagent_invisible CHECK (subagent_id IS NULL OR NOT visible);

CREATE INDEX messages_agent_sequence_idx ON messages (user_id, sequence) WHERE subagent_id IS NULL;
CREATE INDEX messages_subagent_sequence_idx ON messages (subagent_id, sequence) WHERE subagent_id IS NOT NULL;
CREATE INDEX messages_summary_idx ON messages (user_id, subagent_id, sequence) WHERE is_summary;
CREATE INDEX steps_subagent_unfinished_idx ON steps (subagent_id) WHERE subagent_id IS NOT NULL AND finished_at IS NULL;
CREATE INDEX steps_subagent_started_idx ON steps (subagent_id, started_at DESC, id DESC) WHERE subagent_id IS NOT NULL;

CREATE OR REPLACE VIEW main_work AS
SELECT u.id AS user_id
FROM users AS u
CROSS JOIN LATERAL (
    SELECT m.sequence, m.role, m.content, m.generating FROM messages AS m
    WHERE m.user_id = u.id AND m.subagent_id IS NULL
      AND NOT EXISTS (SELECT 1 FROM steps AS s WHERE m.is_summary AND s.id = m.step_id AND s.purpose = 'hot_compact')
    ORDER BY m.sequence DESC LIMIT 1
) AS latest
WHERE latest.sequence > coalesce(u.main_failed_through_sequence, 0)
    AND (latest.generating OR latest.role <> 'assistant'
        OR (jsonb_typeof(latest.content -> 'tool_calls') = 'array' AND latest.content -> 'tool_calls' <> '[]'::jsonb));
