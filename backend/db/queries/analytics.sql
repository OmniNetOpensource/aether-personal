-- 本文件是产品使用埋点与模型消耗的管理看板只读聚合查询集合（sqlc 据此生成代码）。

-- name: GetAdminAnalyticsSummary :one
-- 汇总筛选窗口内的总操作次数、活跃账号数、全站账号总数、活跃会话数，以及 PWA 与移动端事件占比基数。
SELECT
	count(*)::bigint AS total_events,
	count(DISTINCT e.user_id)::bigint AS active_users,
	(SELECT count(*)::bigint FROM users) AS total_users,
	count(DISTINCT e.session_id)::bigint AS active_sessions,
	count(*) FILTER (WHERE e.surface = 'pwa')::bigint AS pwa_events,
	count(*) FILTER (WHERE e.device = 'mobile')::bigint AS mobile_events
FROM analytics_events e
WHERE e.occurred_at >= sqlc.arg(from_at)::timestamptz
	AND e.occurred_at < sqlc.arg(to_at)::timestamptz
	AND (sqlc.narg(user_id)::uuid IS NULL OR e.user_id = sqlc.narg(user_id)::uuid);

-- name: ListAdminAnalyticsFeatures :many
-- 按事件名统计各功能的使用次数、覆盖账号数与最近使用时间，供功能排行展示。
SELECT
	e.event_name,
	count(*)::bigint AS events_count,
	count(DISTINCT e.user_id)::bigint AS users_count,
	max(e.occurred_at)::timestamptz AS last_occurred_at
FROM analytics_events e
WHERE e.occurred_at >= sqlc.arg(from_at)::timestamptz
	AND e.occurred_at < sqlc.arg(to_at)::timestamptz
	AND (sqlc.narg(user_id)::uuid IS NULL OR e.user_id = sqlc.narg(user_id)::uuid)
GROUP BY e.event_name
ORDER BY events_count DESC, e.event_name ASC;

-- name: ListAdminAnalyticsHourly :many
-- 按指定 IANA 时区的本地小时（0-23）汇总操作次数与活跃账号数，用于绘制 24 小时活跃时段分布。
SELECT
	extract(hour FROM e.occurred_at AT TIME ZONE sqlc.arg(tz)::text)::int AS hour,
	count(*)::bigint AS events_count,
	count(DISTINCT e.user_id)::bigint AS users_count
FROM analytics_events e
WHERE e.occurred_at >= sqlc.arg(from_at)::timestamptz
	AND e.occurred_at < sqlc.arg(to_at)::timestamptz
	AND (sqlc.narg(user_id)::uuid IS NULL OR e.user_id = sqlc.narg(user_id)::uuid)
GROUP BY 1
ORDER BY 1 ASC;

-- name: ListAdminAnalyticsDaily :many
-- 按指定 IANA 时区的本地日期（YYYY-MM-DD）汇总每日操作次数与活跃账号数。
SELECT
	to_char(e.occurred_at AT TIME ZONE sqlc.arg(tz)::text, 'YYYY-MM-DD')::text AS day,
	count(*)::bigint AS events_count,
	count(DISTINCT e.user_id)::bigint AS users_count
FROM analytics_events e
WHERE e.occurred_at >= sqlc.arg(from_at)::timestamptz
	AND e.occurred_at < sqlc.arg(to_at)::timestamptz
	AND (sqlc.narg(user_id)::uuid IS NULL OR e.user_id = sqlc.narg(user_id)::uuid)
GROUP BY 1
ORDER BY 1 ASC;

-- name: ListAdminAnalyticsUsageModels :many
-- 按模型汇总筛选窗口内的调用步数、失败步数、输入/缓存/输出 Token 与费用，按费用与总 Token 降序排列。
SELECT
	s.model,
	count(*)::bigint AS steps_count,
	count(*) FILTER (WHERE s.error IS NOT NULL)::bigint AS failed_steps,
	coalesce(sum(s.input_tokens), 0)::bigint AS input_tokens,
	coalesce(sum(s.cached_input_tokens), 0)::bigint AS cached_input_tokens,
	coalesce(sum(s.input_tokens) FILTER (WHERE s.cached_input_tokens IS NOT NULL), 0)::bigint AS cached_measured_input_tokens,
	count(*) FILTER (WHERE s.cached_input_tokens IS NOT NULL)::bigint AS cached_steps,
	coalesce(sum(s.output_tokens), 0)::bigint AS output_tokens,
	coalesce(sum(s.cost), 0)::numeric AS cost,
	count(*) FILTER (WHERE s.cost IS NOT NULL)::bigint AS cost_steps
FROM steps s
WHERE s.started_at >= sqlc.arg(from_at)::timestamptz
	AND s.started_at < sqlc.arg(to_at)::timestamptz
	AND (sqlc.narg(user_id)::uuid IS NULL OR s.user_id = sqlc.narg(user_id)::uuid)
GROUP BY s.model
ORDER BY coalesce(sum(s.cost), 0) DESC, (coalesce(sum(s.input_tokens), 0) + coalesce(sum(s.output_tokens), 0)) DESC, steps_count DESC, s.model ASC;

-- name: ListAdminAnalyticsUsageDaily :many
-- 按指定 IANA 时区的本地日期（YYYY-MM-DD）汇总每日模型调用步数、Token 与费用。
SELECT
	to_char(s.started_at AT TIME ZONE sqlc.arg(tz)::text, 'YYYY-MM-DD')::text AS day,
	count(*)::bigint AS steps_count,
	coalesce(sum(s.input_tokens), 0)::bigint AS input_tokens,
	coalesce(sum(s.cached_input_tokens), 0)::bigint AS cached_input_tokens,
	coalesce(sum(s.output_tokens), 0)::bigint AS output_tokens,
	coalesce(sum(s.cost), 0)::numeric AS cost,
	count(*) FILTER (WHERE s.cost IS NOT NULL)::bigint AS cost_steps
FROM steps s
WHERE s.started_at >= sqlc.arg(from_at)::timestamptz
	AND s.started_at < sqlc.arg(to_at)::timestamptz
	AND (sqlc.narg(user_id)::uuid IS NULL OR s.user_id = sqlc.narg(user_id)::uuid)
GROUP BY 1
ORDER BY 1 ASC;

-- name: ListAdminAnalyticsUsers :many
-- 全站视角按账号汇总前端活跃度与模型消耗（两张表各自先按 user_id 聚合再 FULL OUTER JOIN，避免多对多放大与 N+1 查询）。
WITH scoped_events AS (
	SELECT
		e.user_id,
		e.event_name,
		e.occurred_at,
		to_char(e.occurred_at AT TIME ZONE sqlc.arg(tz)::text, 'YYYY-MM-DD') AS local_day
	FROM analytics_events e
	WHERE e.occurred_at >= sqlc.arg(from_at)::timestamptz
		AND e.occurred_at < sqlc.arg(to_at)::timestamptz
),
event_totals AS (
	SELECT
		s.user_id,
		count(*)::bigint AS events_count,
		count(DISTINCT s.local_day)::bigint AS active_days,
		max(s.occurred_at)::timestamptz AS last_occurred_at
	FROM scoped_events s
	GROUP BY s.user_id
),
user_top_event AS (
	SELECT DISTINCT ON (s.user_id)
		s.user_id,
		s.event_name AS top_event_name
	FROM (
		SELECT user_id, event_name, count(*) AS cnt
		FROM scoped_events
		GROUP BY user_id, event_name
	) s
	ORDER BY s.user_id, s.cnt DESC, s.event_name ASC
),
step_totals AS (
	SELECT
		s.user_id,
		count(*)::bigint AS steps_count,
		coalesce(sum(s.input_tokens), 0)::bigint AS input_tokens,
		coalesce(sum(s.cached_input_tokens), 0)::bigint AS cached_input_tokens,
		coalesce(sum(s.output_tokens), 0)::bigint AS output_tokens,
		coalesce(sum(s.cost), 0)::numeric AS cost,
		count(*) FILTER (WHERE s.cost IS NOT NULL)::bigint AS cost_steps,
		max(s.started_at)::timestamptz AS last_step_at
	FROM steps s
	WHERE s.started_at >= sqlc.arg(from_at)::timestamptz
		AND s.started_at < sqlc.arg(to_at)::timestamptz
	GROUP BY s.user_id
),
combined AS (
	SELECT
		coalesce(et.user_id, st.user_id) AS user_id,
		coalesce(et.events_count, 0)::bigint AS events_count,
		coalesce(et.active_days, 0)::bigint AS active_days,
		coalesce(greatest(et.last_occurred_at, st.last_step_at), et.last_occurred_at, st.last_step_at)::timestamptz AS last_occurred_at,
		coalesce(st.steps_count, 0)::bigint AS steps_count,
		coalesce(st.input_tokens, 0)::bigint AS input_tokens,
		coalesce(st.cached_input_tokens, 0)::bigint AS cached_input_tokens,
		coalesce(st.output_tokens, 0)::bigint AS output_tokens,
		coalesce(st.cost, 0)::numeric AS cost,
		coalesce(st.cost_steps, 0)::bigint AS cost_steps
	FROM event_totals et
	FULL OUTER JOIN step_totals st ON st.user_id = et.user_id
)
SELECT
	u.id AS user_id,
	u.username,
	c.events_count,
	c.active_days,
	coalesce(te.top_event_name, '')::text AS top_event_name,
	c.last_occurred_at,
	c.steps_count,
	c.input_tokens,
	c.cached_input_tokens,
	c.output_tokens,
	c.cost,
	c.cost_steps
FROM combined c
JOIN users u ON u.id = c.user_id
LEFT JOIN user_top_event te ON te.user_id = c.user_id
ORDER BY c.events_count DESC, c.steps_count DESC, c.last_occurred_at DESC
LIMIT 100;
