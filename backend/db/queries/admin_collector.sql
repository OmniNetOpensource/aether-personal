-- 本文件是管理看板 Collector 视图的只读查询集合：汇总待处理队列、近 24 小时吞吐、来源分布、采集令牌活跃度，以及带筛选与游标分页的事件列表（sqlc 据此生成代码）。

-- name: GetAdminCollectorPendingSummary :one
-- 仅扫描 status = 'pending' 的部分索引，统计当前未决策、已暂缓、重试中条数、累计字数与最早入队时间。
SELECT
    count(*)::bigint AS pending_count,
    count(*) FILTER (WHERE triaged_at IS NULL)::bigint AS untriaged_count,
    count(*) FILTER (WHERE triaged_at IS NOT NULL)::bigint AS deferred_count,
    count(*) FILTER (WHERE triaged_at IS NULL AND triage_attempts > 0)::bigint AS retrying_count,
    coalesce(sum(char_length(body)), 0)::bigint AS pending_runes,
    coalesce(min(received_at), to_timestamp(0))::timestamptz AS oldest_pending_at
FROM collector_events
WHERE status = 'pending'
  AND (sqlc.narg(user_id)::uuid IS NULL OR user_id = sqlc.narg(user_id)::uuid);

-- name: GetAdminCollectorRecentSummary :one
-- 利用 occurred_at 倒序索引汇总近 24 小时采集量、已投递、紧急唤醒与决策降级次数。
SELECT
    count(*)::bigint AS events_24h,
    count(*) FILTER (WHERE status = 'delivered')::bigint AS delivered_24h,
    count(*) FILTER (WHERE delivery_reason = 'urgent')::bigint AS urgent_24h,
    count(*) FILTER (WHERE triage_decision = 'fallback')::bigint AS fallback_24h
FROM collector_events
WHERE occurred_at >= sqlc.arg(since_at)::timestamptz
  AND (sqlc.narg(user_id)::uuid IS NULL OR user_id = sqlc.narg(user_id)::uuid);

-- name: ListAdminCollectorSources :many
-- 统计近 30 天内各外部采集来源的总量、当前待处理数与最近发生时间，供看板来源筛选器使用。
SELECT
    source,
    count(*)::bigint AS total_count,
    count(*) FILTER (WHERE status = 'pending')::bigint AS pending_count,
    max(occurred_at)::timestamptz AS last_occurred_at
FROM collector_events
WHERE occurred_at >= sqlc.arg(since_at)::timestamptz
  AND (sqlc.narg(user_id)::uuid IS NULL OR user_id = sqlc.narg(user_id)::uuid)
GROUP BY source
ORDER BY count(*) DESC, source ASC
LIMIT 30;

-- name: ListAdminCollectorTokens :many
-- 只读返回采集令牌的所属账号、名称与最近上报时间，不暴露 token_hash。
SELECT
    ct.id,
    ct.user_id,
    u.username,
    ct.name,
    ct.last_used_at,
    ct.created_at
FROM collector_tokens ct
JOIN users u ON u.id = ct.user_id
WHERE (sqlc.narg(user_id)::uuid IS NULL OR ct.user_id = sqlc.narg(user_id)::uuid)
ORDER BY ct.last_used_at DESC NULLS LAST, ct.created_at DESC, ct.id DESC
LIMIT 100;

-- name: ListAdminCollectorEvents :many
-- 按发生时间倒序分页读取采集事件及决策审计字段，支持账号、状态、来源与关键词筛选。
SELECT
    ce.id,
    ce.user_id,
    u.username,
    ce.source,
    ce.app,
    ce.channel,
    ce.sender,
    ce.body,
    ce.metadata,
    ce.external_id,
    ce.occurred_at,
    ce.received_at,
    ce.status,
    ce.triaged_at,
    ce.triage_attempts,
    ce.triage_retry_at,
    ce.triage_model,
    ce.triage_decision,
    ce.triage_category,
    ce.triage_score,
    ce.triage_confidence,
    ce.delivered_at,
    ce.trigger_sequence,
    ce.delivery_reason
FROM collector_events ce
JOIN users u ON u.id = ce.user_id
WHERE (sqlc.narg(user_id)::uuid IS NULL OR ce.user_id = sqlc.narg(user_id)::uuid)
  AND (
      sqlc.arg(status_filter)::text = ''
      OR (sqlc.arg(status_filter)::text = 'pending' AND ce.status = 'pending')
      OR (sqlc.arg(status_filter)::text = 'untriaged' AND ce.status = 'pending' AND ce.triaged_at IS NULL)
      OR (sqlc.arg(status_filter)::text = 'deferred' AND ce.status = 'pending' AND ce.triaged_at IS NOT NULL)
      OR (sqlc.arg(status_filter)::text = 'delivered' AND ce.status = 'delivered')
  )
  AND (sqlc.arg(source_filter)::text = '' OR ce.source = sqlc.arg(source_filter)::text)
  AND (
      sqlc.arg(keyword)::text = ''
      OR lower(ce.app) LIKE '%' || lower(sqlc.arg(keyword)::text) || '%'
      OR lower(ce.channel) LIKE '%' || lower(sqlc.arg(keyword)::text) || '%'
      OR lower(ce.sender) LIKE '%' || lower(sqlc.arg(keyword)::text) || '%'
      OR lower(ce.body) LIKE '%' || lower(sqlc.arg(keyword)::text) || '%'
      OR lower(ce.external_id) LIKE '%' || lower(sqlc.arg(keyword)::text) || '%'
  )
  AND (
      sqlc.narg(cursor_at)::timestamptz IS NULL
      OR (ce.occurred_at, ce.id) < (sqlc.narg(cursor_at)::timestamptz, sqlc.narg(cursor_id)::uuid)
  )
ORDER BY ce.occurred_at DESC, ce.id DESC
LIMIT sqlc.arg(page_limit)::integer;
