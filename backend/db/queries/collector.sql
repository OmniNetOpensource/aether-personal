-- 本文件是通用外部消息采集的查询集合：管理采集令牌、幂等写入采集事件、扫描与锁定到期未汇总批次，以及供 Agent 按条件检索历史采集事件（sqlc 据此生成代码）。

-- name: CreateCollectorToken :one
INSERT INTO collector_tokens (user_id, name, token_hash)
VALUES ($1, $2, $3)
RETURNING id, name, last_used_at, created_at;

-- name: ListCollectorTokens :many
SELECT id, name, last_used_at, created_at
FROM collector_tokens
WHERE user_id = $1
ORDER BY created_at DESC, id DESC;

-- name: DeleteCollectorToken :execrows
DELETE FROM collector_tokens
WHERE user_id = $1 AND id = $2;

-- name: GetCollectorTokenByHash :one
SELECT id, user_id
FROM collector_tokens
WHERE token_hash = $1;

-- name: TouchCollectorTokenUsed :exec
-- 同一令牌 1 分钟内高频上报时跳过重复写库，减少无谓行锁。
UPDATE collector_tokens
SET last_used_at = now()
WHERE id = $1 AND (last_used_at IS NULL OR last_used_at < now() - interval '1 minute');

-- name: InsertCollectorEvent :execrows
-- 采集端重传同一 (user_id, source, external_id) 时静默跳过，保证上报幂等。
INSERT INTO collector_events (
    user_id, source, app, channel, sender, body, metadata, external_id, occurred_at
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
ON CONFLICT (user_id, source, external_id) DO NOTHING;

-- name: InsertServerErrorCollectorEvent :execrows
-- 服务端错误监控写入指定接收人的采集事件：若错误关联具体用户，在同一次写入中解析其当前用户名作为 sender，避免额外查询。
INSERT INTO collector_events (
    user_id, source, app, channel, sender, body, metadata, external_id, occurred_at
)
VALUES (
    sqlc.arg(user_id),
    sqlc.arg(source),
    sqlc.arg(app),
    sqlc.arg(channel),
    COALESCE(
        (SELECT username FROM users WHERE id = sqlc.narg(actor_user_id)::uuid),
        sqlc.arg(fallback_sender)::text
    ),
    sqlc.arg(body),
    sqlc.arg(metadata),
    sqlc.arg(external_id),
    sqlc.arg(occurred_at)
)
ON CONFLICT (user_id, source, external_id) DO NOTHING;

-- name: ListUsersWithDueCollectorEvents :many
SELECT DISTINCT user_id
FROM collector_events
WHERE status = 'pending' AND received_at <= $1
LIMIT 100;

-- name: LockDueCollectorEventsForUser :many
-- 仅在持有 LockUserMessages 后调用；锁定本次汇总窗口内的全部待处理事件，确保入消息与标已投递严格一致。
SELECT id, source, app, channel, sender, body, metadata, occurred_at, received_at
FROM collector_events
WHERE user_id = $1 AND status = 'pending' AND received_at <= $2
ORDER BY occurred_at ASC, id ASC
FOR UPDATE;

-- name: MarkCollectorEventsDelivered :exec
UPDATE collector_events
SET status = 'delivered',
    delivered_at = now(),
    trigger_sequence = sqlc.arg(trigger_sequence)
WHERE id = ANY(sqlc.arg(ids)::uuid[]);

-- name: HasCollectorAccess :one
-- 判断用户是否配置过采集令牌或存有历史采集事件，用于决定是否向 Main 暴露采集检索工具。
SELECT (
    EXISTS (SELECT 1 FROM collector_tokens WHERE user_id = sqlc.arg(user_id)::uuid)
    OR EXISTS (SELECT 1 FROM collector_events WHERE user_id = sqlc.arg(user_id)::uuid)
)::boolean;

-- name: SearchCollectorEvents :many
SELECT id, source, app, channel, sender, body, occurred_at, status
FROM collector_events
WHERE user_id = sqlc.arg(user_id)
  AND (sqlc.arg(source)::text = '' OR source = sqlc.arg(source)::text)
  AND (sqlc.arg(app)::text = '' OR lower(app) LIKE '%' || lower(sqlc.arg(app)::text) || '%')
  AND (sqlc.arg(channel)::text = '' OR lower(channel) LIKE '%' || lower(sqlc.arg(channel)::text) || '%')
  AND (
      sqlc.arg(keyword)::text = ''
      OR lower(channel) LIKE '%' || lower(sqlc.arg(keyword)::text) || '%'
      OR lower(sender) LIKE '%' || lower(sqlc.arg(keyword)::text) || '%'
      OR lower(body) LIKE '%' || lower(sqlc.arg(keyword)::text) || '%'
  )
  AND (sqlc.narg(since)::timestamptz IS NULL OR occurred_at >= sqlc.narg(since)::timestamptz)
  AND (sqlc.narg(until)::timestamptz IS NULL OR occurred_at <= sqlc.narg(until)::timestamptz)
ORDER BY occurred_at DESC, id DESC
LIMIT sqlc.arg(limit_count)::integer;
