-- 本文件是管理看板的查询集合：提供账号与模型配置、步骤用量汇总、Main 状态、运行时间线与发布记录（sqlc 据此生成代码）。

-- name: GetAdminStepUsage :one
-- 汇总筛选窗口内的步骤数、输入/缓存/输出 Token 与费用；未选用户时汇总全站，选用户后汇总该用户的全部步骤。
SELECT
	count(*)::bigint AS steps_count,
	count(*) FILTER (WHERE s.purpose IN ('compact', 'hot_compact'))::bigint AS compact_steps,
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
	AND (sqlc.narg(user_id)::uuid IS NULL OR s.user_id = sqlc.narg(user_id)::uuid);

-- name: ListAdminUsers :many
-- 随账号列表读取当前主备模型，保留没有模型配置或运行记录的账号。
SELECT u.id, u.username, u.created_at, m.main_model, m.backup_model
FROM users u
LEFT JOIN user_model_settings m ON m.user_id = u.id
WHERE (sqlc.narg(user_id)::uuid IS NULL OR u.id = sqlc.narg(user_id)::uuid)
ORDER BY u.created_at DESC, u.id DESC
LIMIT 200;

-- name: GetAdminAgentStatus :one
-- 返回选中用户 Main 的当前运行状态。
SELECT u.id AS user_id, u.username,
	CASE
		WHEN latest.sequence > coalesce(u.main_failed_through_sequence, 0)
			AND (latest.generating OR latest.role <> 'assistant'
				OR (jsonb_typeof(latest.content -> 'tool_calls') = 'array' AND latest.content -> 'tool_calls' <> '[]'::jsonb))
			THEN 'processing'
		WHEN u.main_failed_through_sequence >= (SELECT max(m.sequence) FROM messages m WHERE m.user_id = u.id) THEN 'failed'
		ELSE 'idle'
	END::text AS status
FROM users u
LEFT JOIN LATERAL (
	SELECT m.sequence, m.role, m.content, m.generating
	FROM messages m
	WHERE m.user_id = u.id
		AND NOT EXISTS (SELECT 1 FROM steps s WHERE m.is_summary AND s.id = m.step_id AND s.purpose = 'hot_compact')
	ORDER BY m.sequence DESC LIMIT 1
) latest ON true
WHERE u.id = sqlc.arg(selected_user_id)::uuid;

-- name: ListAdminTimeline :many
-- 读取选中用户 Main 的消息时间线并关联单步用量，使用单调不回退的 order_at 与序号游标翻页。
WITH user_messages AS MATERIALIZED (
	SELECT m.*, max(m.created_at) OVER (ORDER BY m.sequence) AS order_at
	FROM messages m
	WHERE m.user_id = sqlc.arg(user_id)::uuid
		AND NOT m.generating
)
SELECT m.id, m.sequence::bigint AS sequence, m.created_at AS at, m.order_at::timestamptz AS order_at,
	m.role, m.content, m.sender, m.is_summary, m.step_id,
	s.model AS step_model, s.purpose AS step_purpose,
	s.input_tokens AS step_input_tokens, s.cached_input_tokens AS step_cached_input_tokens,
	s.output_tokens AS step_output_tokens, s.cost AS step_cost
FROM user_messages m
LEFT JOIN steps s ON (m.role = 'assistant' OR m.is_summary) AND s.id = m.step_id
WHERE m.created_at >= sqlc.arg(from_at)::timestamptz AND m.created_at < sqlc.arg(to_at)::timestamptz
	AND (sqlc.narg(cursor_at)::timestamptz IS NULL
		OR (m.order_at, m.sequence, m.id) < (sqlc.narg(cursor_at)::timestamptz, sqlc.arg(cursor_sequence)::bigint, sqlc.narg(cursor_id)::uuid))
ORDER BY m.order_at DESC, m.sequence DESC, m.id DESC LIMIT sqlc.arg(page_limit)::integer;

-- name: ListAdminDeployments :many
-- 读取指定时间窗口内已完成的生产发布记录，按发布时间升序返回供运行时间线插入标记。
SELECT id, revision, summary, deployed_at
FROM deployments
WHERE deployed_at >= sqlc.arg(from_at)::timestamptz
	AND deployed_at < sqlc.arg(to_at)::timestamptz
ORDER BY deployed_at ASC, id ASC
LIMIT 200;
