-- 本迁移为同步 delegate_research 断点续跑增加关联字段：用 (parent_step_id, tool_call_id) 唯一绑定 Main 的某次调研调用与子助手记录。

-- +goose Up
ALTER TABLE subagents
    ADD COLUMN parent_step_id uuid REFERENCES steps(id) ON DELETE CASCADE,
    ADD COLUMN tool_call_id text CHECK (tool_call_id IS NULL OR length(btrim(tool_call_id)) > 0),
    ADD CONSTRAINT subagents_parent_call_pair CHECK ((parent_step_id IS NULL) = (tool_call_id IS NULL));

CREATE UNIQUE INDEX subagents_parent_call_idx
    ON subagents (parent_step_id, tool_call_id)
    WHERE parent_step_id IS NOT NULL;

-- +goose Down
DROP INDEX subagents_parent_call_idx;

ALTER TABLE subagents
    DROP CONSTRAINT subagents_parent_call_pair,
    DROP COLUMN tool_call_id,
    DROP COLUMN parent_step_id;
