-- 本文件判断用户是否已产生压缩归档的历史消息，供 aether sql 视图开放判定与管理看板系统提示词还原共用。

-- name: HasArchivedHistory :one
-- 判断用户是否已有压缩归档的历史消息（命中 messages_summary_idx）。
SELECT EXISTS (
    SELECT 1 FROM messages
    WHERE user_id = sqlc.arg(user_id)::uuid AND is_summary
)::boolean;
