-- 本文件是管理看板的查询集合：提供用户列表、步骤用量汇总、Main 状态、Main 与内嵌调研子助手的时间线及单条消息详情（sqlc 据此生成代码）。

-- name: GetAdminStepUsage :one
-- 汇总筛选窗口内的步骤数、输入/缓存/输出 Token 与费用；未选用户时汇总全站，选用户后汇总该用户的 Main 与调研子助手全部步骤。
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
-- 列出用户供看板下拉框选择，按创建时间倒序排列。
SELECT u.id, u.username, u.created_at
FROM users u
WHERE (sqlc.narg(user_id)::uuid IS NULL OR u.id = sqlc.narg(user_id)::uuid)
ORDER BY u.created_at DESC, u.id DESC
LIMIT 200;

-- name: GetAdminAgentStatus :one
-- 返回选中用户 Main 的当前运行状态（同步子助手运行期间 Main 自身处于处理中）。
SELECT u.id AS user_id, u.username,
	CASE
		WHEN EXISTS (SELECT 1 FROM main_work w WHERE w.user_id = u.id) THEN 'processing'
		WHEN u.main_failed_through_sequence >= (SELECT max(m.sequence) FROM messages m WHERE m.user_id = u.id AND m.subagent_id IS NULL) THEN 'failed'
		ELSE 'idle'
	END::text AS status
FROM users u
WHERE u.id = sqlc.arg(selected_user_id)::uuid;

-- name: ListAdminTimeline :many
-- 读取选中用户 Main 的消息时间线并关联单步用量，显式过滤 subagent_id IS NULL 以命中部分索引，使用单调不回退的 order_at 与序号游标翻页。
WITH user_messages AS MATERIALIZED (
	SELECT m.*, max(m.created_at) OVER (ORDER BY m.sequence) AS order_at
	FROM messages m
	WHERE m.user_id = sqlc.arg(user_id)::uuid
		AND m.subagent_id IS NULL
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

-- name: ListAdminSubagentsByParentSteps :many
-- 按 Main 当页涉及 delegate_research 的步骤 ID 批量查询关联的子助手状态与步骤用量汇总，避免逐条卡片 N+1 查询。
SELECT
	sa.id,
	sa.parent_step_id,
	sa.tool_call_id,
	sa.title,
	sa.status,
	sa.error,
	sa.started_at,
	sa.finished_at,
	count(s.id)::bigint AS steps_count,
	coalesce(sum(s.input_tokens), 0)::bigint AS input_tokens,
	coalesce(sum(s.output_tokens), 0)::bigint AS output_tokens,
	coalesce(sum(s.cost), 0)::numeric AS cost,
	count(s.cost)::bigint AS cost_steps
FROM subagents sa
LEFT JOIN steps s ON s.subagent_id = sa.id
WHERE sa.user_id = sqlc.arg(user_id)::uuid
	AND sa.parent_step_id = ANY(sqlc.arg(parent_step_ids)::uuid[])
GROUP BY sa.id;

-- name: GetAdminSubagentSummary :one
-- 读取单个调研子助手的状态与步骤用量汇总，供 delegate_research 卡片内嵌过程刷新时同步最新元信息。
SELECT
	sa.id,
	sa.title,
	sa.status,
	sa.error,
	sa.started_at,
	sa.finished_at,
	count(s.id)::bigint AS steps_count,
	coalesce(sum(s.input_tokens), 0)::bigint AS input_tokens,
	coalesce(sum(s.output_tokens), 0)::bigint AS output_tokens,
	coalesce(sum(s.cost), 0)::numeric AS cost,
	count(s.cost)::bigint AS cost_steps
FROM subagents sa
LEFT JOIN steps s ON s.subagent_id = sa.id
WHERE sa.user_id = sqlc.arg(user_id)::uuid
	AND sa.id = sqlc.arg(subagent_id)::uuid
GROUP BY sa.id;

-- name: ListAdminSubagentTimeline :many
-- 按时间正序读取单个调研子助手的完整消息轨迹与单步用量，直接命中 messages_subagent_sequence_idx 且不受主时间线窗口截断。
SELECT m.id, m.sequence::bigint AS sequence, m.created_at AS at,
	m.role, m.content, m.sender, m.is_summary,
	s.model AS step_model, s.purpose AS step_purpose,
	s.input_tokens AS step_input_tokens, s.cached_input_tokens AS step_cached_input_tokens,
	s.output_tokens AS step_output_tokens, s.cost AS step_cost
FROM messages m
LEFT JOIN steps s ON (m.role = 'assistant' OR m.is_summary) AND s.id = m.step_id
WHERE m.user_id = sqlc.arg(user_id)::uuid
	AND m.subagent_id = sqlc.arg(subagent_id)::uuid
	AND NOT m.generating
ORDER BY m.sequence ASC, m.id ASC
LIMIT sqlc.arg(page_limit)::integer;

-- name: GetAdminTimelineMessage :one
SELECT role, content FROM messages WHERE id = $1;
