-- 本文件是通用外部消息采集的查询集合：校验采集令牌、幂等写入采集事件、扫描待决策或达累积阈值的批次、更新决策状态，以及供 Agent 按条件检索历史采集事件（sqlc 据此生成代码）。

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

-- name: ListUsersWithPendingCollectorWork :many
-- 单次聚合扫描满足累积唤醒阈值（条数/总字数/最长等待）或到达 1 分钟决策窗口的用户，避免 N+1 与全表扫描。
SELECT
    user_id,
    count(*)::bigint AS pending_count,
    coalesce(sum(char_length(body)), 0)::bigint AS pending_runes,
    min(received_at)::timestamptz AS oldest_received_at,
    coalesce(
        min(coalesce(triage_retry_at, received_at + interval '1 minute'))
            FILTER (WHERE triaged_at IS NULL) <= sqlc.arg(triage_now)::timestamptz,
        false
    )::boolean AS has_due_triage
FROM collector_events
WHERE status = 'pending'
GROUP BY user_id
HAVING
    count(*) >= sqlc.arg(max_count)::bigint
    OR coalesce(sum(char_length(body)), 0) >= sqlc.arg(max_runes)::bigint
    OR min(received_at) <= sqlc.arg(max_wait_cutoff)::timestamptz
    OR min(coalesce(triage_retry_at, received_at + interval '1 minute'))
        FILTER (WHERE triaged_at IS NULL) <= sqlc.arg(triage_now)::timestamptz
ORDER BY min(received_at) ASC, user_id ASC
LIMIT 100;

-- name: ListUntriagedCollectorEventsForUser :many
-- 快照当前用户尚未完成决策模型评估的待处理事件；按时间正序取出且不持锁，供决策模型 HTTP 调用使用。
SELECT id, source, app, channel, sender, body, occurred_at, received_at, triage_attempts
FROM collector_events
WHERE user_id = $1 AND status = 'pending' AND triaged_at IS NULL
ORDER BY occurred_at ASC, id ASC
LIMIT 100;

-- name: ListTriagedPendingCollectorSummaryForUser :many
-- 按通道汇总当前用户已判定暂缓、仍待投递的积压事件，供决策模型识别跨分钟持续报错或重复催促，复用 pending 部分索引且不持锁。
SELECT
    source,
    app,
    channel,
    count(*)::bigint AS event_count,
    coalesce(
        string_agg(DISTINCT sender, ', ' ORDER BY sender) FILTER (WHERE sender <> ''),
        ''
    )::text AS senders,
    min(occurred_at)::timestamptz AS first_occurred_at,
    max(occurred_at)::timestamptz AS last_occurred_at
FROM collector_events
WHERE user_id = $1
  AND status = 'pending'
  AND triaged_at IS NOT NULL
GROUP BY source, app, channel
ORDER BY count(*) DESC, max(occurred_at) DESC
LIMIT 20;

-- name: MarkCollectorEventsTriaged :exec
-- 将本批事件的决策审计结果写入库并标记为已决策；仅作用于仍处于 pending 的行，避免覆盖并发投递结果。
UPDATE collector_events
SET triaged_at = now(),
    triage_retry_at = NULL,
    triage_model = sqlc.narg(triage_model)::text,
    triage_decision = sqlc.narg(triage_decision)::text,
    triage_category = sqlc.narg(triage_category)::text,
    triage_score = sqlc.narg(triage_score)::double precision,
    triage_confidence = sqlc.narg(triage_confidence)::double precision
WHERE id = ANY(sqlc.arg(ids)::uuid[])
  AND status = 'pending';

-- name: RecordCollectorTriageFailure :exec
-- 决策模型临时失败时递增尝试次数并按次数设置退避（第 1 次 1 分钟、第 2 次 5 分钟）；达到上限后标记已决策并记为降级走累积投递。
UPDATE collector_events
SET triage_attempts = triage_attempts + 1,
    triaged_at = CASE
        WHEN triage_attempts + 1 >= sqlc.arg(max_attempts)::smallint THEN now()
        ELSE NULL
    END,
    triage_retry_at = CASE
        WHEN triage_attempts + 1 >= sqlc.arg(max_attempts)::smallint THEN NULL
        WHEN triage_attempts = 0 THEN now() + interval '1 minute'
        ELSE now() + interval '5 minutes'
    END,
    triage_model = CASE
        WHEN triage_attempts + 1 >= sqlc.arg(max_attempts)::smallint THEN sqlc.arg(triage_model)::text
        ELSE triage_model
    END,
    triage_decision = CASE
        WHEN triage_attempts + 1 >= sqlc.arg(max_attempts)::smallint THEN 'fallback'
        ELSE triage_decision
    END
WHERE id = ANY(sqlc.arg(ids)::uuid[])
  AND status = 'pending'
  AND triaged_at IS NULL;

-- name: LockAllPendingCollectorEventsForUser :many
-- 仅在持有 LockUserMessages 后调用；锁定该用户全部待处理事件，确保紧急或累积唤醒时一次性清空队列且入消息与标已投递严格一致。
SELECT id, source, app, channel, sender, body, metadata, occurred_at, received_at
FROM collector_events
WHERE user_id = $1 AND status = 'pending'
ORDER BY occurred_at ASC, id ASC
FOR UPDATE;

-- name: MarkCollectorEventsDelivered :exec
UPDATE collector_events
SET status = 'delivered',
    delivered_at = now(),
    trigger_sequence = sqlc.arg(trigger_sequence),
    delivery_reason = sqlc.arg(delivery_reason)::text,
    triaged_at = coalesce(triaged_at, now()),
    triage_retry_at = NULL
WHERE id = ANY(sqlc.arg(ids)::uuid[]);

-- name: HasCollectorAccess :one
-- 判断用户是否配置过采集令牌或存有历史采集事件，用于决定是否向 Main 系统提示词注入外部采集 API 说明。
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
