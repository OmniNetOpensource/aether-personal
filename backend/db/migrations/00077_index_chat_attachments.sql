-- 本迁移在 messages 表上建立聊天附件部分索引，只覆盖含文件或图片的可见消息，避免历史附件浏览全表扫描。

-- +goose Up
CREATE INDEX messages_chat_attachments_idx
    ON messages (user_id, id DESC)
    WHERE visible
      AND role IN ('user', 'tool')
      AND (
          (content -> 'parts') @> '[{"type":"file"}]'::jsonb
          OR (content -> 'parts') @> '[{"type":"image"}]'::jsonb
      );

-- +goose Down
DROP INDEX messages_chat_attachments_idx;
