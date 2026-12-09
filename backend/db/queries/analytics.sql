-- 本文件是产品使用埋点的管理看板只读聚合查询集合（sqlc 据此生成代码）。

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

-- name: ListAdminAnalyticsUsers :many
-- 全站视角按账号汇总操作次数、活跃天数、最常用功能与最近活跃时间，单次扫描窗口内事件避免 N+1 查询。
WITH scoped AS (
	SELECT
		e.user_id,
		e.event_name,
		e.occurred_at,
		to_char(e.occurred_at AT TIME ZONE sqlc.arg(tz)::text, 'YYYY-MM-DD') AS local_day
	FROM analytics_events e
	WHERE e.occurred_at >= sqlc.arg(from_at)::timestamptz
		AND e.occurred_at < sqlc.arg(to_at)::timestamptz
),
user_totals AS (
	SELECT
		s.user_id,
		count(*)::bigint AS events_count,
		count(DISTINCT s.local_day)::bigint AS active_days,
		max(s.occurred_at)::timestamptz AS last_occurred_at
	FROM scoped s
	GROUP BY s.user_id
),
user_top_event AS (
	SELECT DISTINCT ON (s.user_id)
		s.user_id,
		s.event_name AS top_event_name
	FROM (
		SELECT user_id, event_name, count(*) AS cnt
		FROM scoped
		GROUP BY user_id, event_name
	) s
	ORDER BY s.user_id, s.cnt DESC, s.event_name ASC
)
SELECT
	u.id AS user_id,
	u.username,
	t.events_count,
	t.active_days,
	coalesce(te.top_event_name, '')::text AS top_event_name,
	t.last_occurred_at
FROM user_totals t
JOIN users u ON u.id = t.user_id
LEFT JOIN user_top_event te ON te.user_id = t.user_id
ORDER BY t.events_count DESC, t.last_occurred_at DESC
LIMIT 100;
