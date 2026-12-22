-- 本文件管理消息内独立问答卡片（Question/Choice/MultiChoice/QuickReply）的写入、批量读取与原子回答/跳过。

-- name: InsertMessageQuestion :exec
INSERT INTO message_questions (message_id, user_id, position, component, title, description, submit_label, fields, status)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'active');

-- name: ListMessageQuestionsByMessageIDs :many
-- 按消息集合批量取回全部问题并按出现顺序排列，避免逐条查询产生 N+1。
SELECT id, message_id, position, component, title, description, submit_label, fields, status, answer
FROM message_questions
WHERE user_id = $1 AND message_id = ANY(sqlc.arg(message_ids)::uuid[])
ORDER BY message_id, position;

-- name: GetActiveMessageQuestion :one
-- 在用户消息锁内读取待答问题定义用于服务端字段校验。
SELECT id, message_id, position, component, title, description, submit_label, fields
FROM message_questions
WHERE id = $1 AND user_id = $2 AND status = 'active';

-- name: AnswerMessageQuestion :one
-- 原子地将 active 问题推进为 answered 并记录回答摘要；并发重复提交或已结束时返回 pgx.ErrNoRows。
UPDATE message_questions
SET status = 'answered', answer = $3, answered_at = now()
WHERE id = $1 AND user_id = $2 AND status = 'active'
RETURNING id, message_id, position, component, title, status, answer;

-- name: SkipMessageQuestion :one
-- 原子地将 active 问题推进为 skipped；并发重复提交或已结束时返回 pgx.ErrNoRows。
UPDATE message_questions
SET status = 'skipped', answer = '', answered_at = now()
WHERE id = $1 AND user_id = $2 AND status = 'active'
RETURNING id, message_id, position, component, title, status, answer;
