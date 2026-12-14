-- 本文件提供用户记忆读取、后台增量提炼及事务写回查询。

-- name: ListMemoryFiles :many
SELECT path, octet_length(content)::bigint AS bytes FROM memory_files
WHERE user_id = $1 ORDER BY path;

-- name: GetMemoryFile :one
SELECT content FROM memory_files WHERE user_id = $1 AND path = $2;

-- name: ListAdminMemoryFiles :many
-- 管理看板只读清单：按路径排序返回单文件字符数、字节数与最近更新时间。
SELECT path, char_length(content)::bigint AS chars, octet_length(content)::bigint AS bytes, updated_at
FROM memory_files
WHERE user_id = $1
ORDER BY path;

-- name: GetAdminMemoryFile :one
-- 管理看板只读单文件详情：返回正文及字符数、字节数与更新时间。
SELECT path, content, char_length(content)::bigint AS chars, octet_length(content)::bigint AS bytes, updated_at
FROM memory_files
WHERE user_id = $1 AND path = $2;

-- name: InitMemorySchedule :exec
INSERT INTO schedules (user_id, title, context, cron, timezone, next_run_at, memory_cursor)
VALUES ($1, '每日记忆整理', '从新增对话中提炼长期偏好、重要背景与持续目标，静默更新记忆。', '0 3 * * *', 'Asia/Shanghai', $2, 0)
ON CONFLICT (user_id) WHERE memory_cursor IS NOT NULL DO NOTHING;

-- name: ClaimMemorySchedule :one
-- 一次只领取一批，模型请求期间不占用事务。失败或宕机后允许其他实例重新领取。
UPDATE schedules SET memory_retry_at = now() + interval '30 minutes', updated_at = now()
WHERE id = (
    SELECT s.id FROM schedules s
    WHERE s.memory_cursor IS NOT NULL AND NOT s.paused AND s.next_run_at <= now()
      AND (s.memory_retry_at IS NULL OR s.memory_retry_at <= now())
    ORDER BY s.next_run_at, s.id LIMIT 1 FOR UPDATE SKIP LOCKED
)
RETURNING *;

-- name: ListMemoryMessages :many
-- 只读可见对话，不带工具回执、系统事件、推理或附件正文。
SELECT sequence, created_at, role, generating, substr(chat_message_text(content, role),
    CASE WHEN sequence = sqlc.arg(cursor_sequence)::bigint THEN sqlc.arg(message_offset)::integer + 1 ELSE 1 END,
    48001)::text AS body
FROM messages
WHERE user_id = sqlc.arg(user_id) AND sequence >= sqlc.arg(cursor_sequence)::bigint
  AND (generating OR (visible AND NOT is_summary
       AND ((role = 'user' AND sender = 'user') OR role = 'assistant')))
ORDER BY sequence LIMIT 65;

-- name: ReadMemoryTopics :many
SELECT path, content FROM memory_files WHERE user_id = $1 ORDER BY path LIMIT 65;

-- name: FinishMemoryBatch :execrows
-- 领取后被改期、暂停或重新领取的旧结果不能提交。
UPDATE schedules SET memory_cursor = $2, memory_offset = $5, next_run_at = $3, memory_retry_at = NULL, updated_at = now()
WHERE id = $1 AND updated_at = $4 AND NOT paused AND memory_retry_at > now();

-- name: SaveMemoryTopic :exec
INSERT INTO memory_files (user_id, path, content) VALUES ($1, $2, $3)
ON CONFLICT (user_id, path) DO UPDATE SET content = EXCLUDED.content, updated_at = now()
WHERE memory_files.content IS DISTINCT FROM EXCLUDED.content;
