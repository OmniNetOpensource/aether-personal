-- 本迁移新增 pending_hot_compactions 表与到期索引，用于持久化回复后延迟热压缩的待执行记录，支持多实例抢占、重启恢复与新输入取消。

-- +goose Up
CREATE TABLE pending_hot_compactions (
    user_id uuid PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    step_id uuid NOT NULL REFERENCES steps(id) ON DELETE CASCADE,
    reply_id uuid NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
    due_at timestamptz NOT NULL
);

CREATE INDEX pending_hot_compactions_due_idx ON pending_hot_compactions (due_at);

-- +goose Down
-- 按无删除规范（00097+）不执行表或索引删除，保留幂等空操作。
SELECT 1;
