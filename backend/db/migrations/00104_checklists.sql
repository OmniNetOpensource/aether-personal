-- 清单独立于聊天消息，所有历史引用读取同一份当前进度。

-- +goose Up
CREATE SEQUENCE checklist_versions;
CREATE TABLE checklists (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    title text NOT NULL,
    version bigint NOT NULL DEFAULT nextval('checklist_versions'),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    pending_context boolean NOT NULL DEFAULT false,
    context_step uuid
);
CREATE INDEX checklists_recent ON checklists (user_id, version DESC);
CREATE INDEX checklists_pending ON checklists (user_id, version DESC) WHERE pending_context;

CREATE TABLE checklist_items (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    checklist_id uuid NOT NULL REFERENCES checklists(id) ON DELETE CASCADE,
    content text NOT NULL,
    position bigint NOT NULL,
    checked boolean NOT NULL DEFAULT false,
    checked_at timestamptz,
    UNIQUE (checklist_id, position)
);

-- 卡片、工具和运行时上下文共用有序快照，空清单保持空数组。
CREATE VIEW checklist_snapshots AS
SELECT c.user_id, c.id, jsonb_build_object(
    'id', c.id, 'title', c.title, 'version', c.version,
    'items', COALESCE((SELECT jsonb_agg(jsonb_build_object(
        'id', i.id, 'content', i.content, 'checked', i.checked, 'checked_at', i.checked_at
    ) ORDER BY i.position) FROM checklist_items i WHERE i.checklist_id = c.id), '[]'::jsonb)
) AS snapshot FROM checklists c;

-- +goose Down
-- 保留用户数据与结构。
SELECT 1;
