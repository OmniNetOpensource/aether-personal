-- 附件会话与原登录同生命周期，工作区上传元数据仅供本人引用。

-- +goose Up
ALTER TABLE sessions ADD COLUMN media_token_hash bytea UNIQUE;

CREATE TABLE workspace_uploads (
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    source text NOT NULL,
    name text NOT NULL,
    size bigint NOT NULL,
    mime_type text NOT NULL,
    PRIMARY KEY (user_id, source)
);

-- 助手正文内引用的文件也进入共享列表，沿用消息游标分页。
CREATE INDEX messages_inline_attachments_idx ON messages (user_id, id DESC)
WHERE visible AND role IN ('user','tool','assistant')
 AND ((content -> 'parts') @> '[{"type":"file"}]'::jsonb
   OR (content -> 'parts') @> '[{"type":"image"}]'::jsonb);

-- +goose Down
-- 保留已有数据和结构。
SELECT 1;
