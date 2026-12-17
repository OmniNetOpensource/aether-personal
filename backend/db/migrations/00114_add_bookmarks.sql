-- 记录用户一键收藏的助手回答，按用户与消息唯一去重，并支持按收藏时间倒序游标分页。

-- +goose Up
CREATE TABLE IF NOT EXISTS bookmarks (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    message_id uuid NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (user_id, message_id)
);

CREATE INDEX IF NOT EXISTS bookmarks_user_id_desc_idx ON bookmarks (user_id, id DESC);

-- +goose Down
-- 回退应用时保留已收藏记录，旧版本忽略该表。
SELECT 1;
