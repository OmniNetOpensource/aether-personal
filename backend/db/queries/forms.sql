-- 本文件提供 Agent 待填通用表单请求的读写与终态推进查询，以及提交后写入用户可见脱敏消息的语句（sqlc 据此生成代码）。

-- name: SupersedePendingInteractions :exec
-- 发起新交互前，在用户消息锁内同时收起普通表单和登录请求。
WITH replaced_credentials AS (
    UPDATE credential_requests c SET status = 'superseded', resolved_at = now()
    WHERE c.user_id = sqlc.arg(user_id) AND c.status = 'pending'
)
UPDATE form_requests f
SET status = 'superseded', resolved_at = now()
WHERE f.user_id = sqlc.arg(user_id) AND f.status = 'pending';

-- name: InsertFormRequest :one
-- 关联助手回复的请求由 OpenUI 展示，独立抽屉请求不带 message_id。
INSERT INTO form_requests (user_id, title, description, submit_label, fields, status, message_id, component)
VALUES ($1, $2, $3, $4, $5, 'pending', $6, $7)
RETURNING id, title, description, submit_label, fields, status, created_at;

-- name: GetPendingFormRequest :one
-- 按部分唯一索引点查当前用户唯一的 pending 通用表单请求，无待处理请求时返回 pgx.ErrNoRows。
SELECT id, title, description, submit_label, fields, created_at, message_id, component
FROM form_requests
WHERE user_id = $1 AND status = 'pending';

-- name: ResolveFormRequest :one
-- 原子地将指定 pending 表单推进到终态（submitted 或 cancelled），并发重复提交或已取代时返回 pgx.ErrNoRows。
UPDATE form_requests
SET status = $3, resolved_at = now()
WHERE id = $1 AND user_id = $2 AND status = 'pending'
RETURNING id, title, description, submit_label, fields, status, created_at, resolved_at, component;

-- name: InsertVisibleFormMessage :one
-- 写入用户提交表单后的消息行：对聊天界面展示脱敏后的 user_text，同时将真实提交载荷保存在 content 中供 Main 继续执行。
INSERT INTO messages (user_id, role, content, sender, visible)
VALUES ($1, 'user', $2, 'user', true)
RETURNING id, role, sender, client_message_id, content, created_at,
    coalesce(chat_updated_sequence, sequence)::bigint AS change_cursor, ''::text AS form_status;
