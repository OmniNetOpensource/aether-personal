-- 本文件提供已压缩归档历史消息的只读查询集合，供 /api/agent/v1/history 接口与管理看板系统提示词还原共用。

-- name: HasArchivedHistory :one
-- 判断用户是否已有压缩归档的历史消息（命中 messages_summary_idx）。
SELECT EXISTS (
    SELECT 1 FROM messages
    WHERE user_id = sqlc.arg(user_id)::uuid AND is_summary
)::boolean;

-- name: SearchArchivedMessages :many
-- 关键词检索：固定使用 chat_message_text ILIKE 命中部分 GIN 索引 messages_chat_text_trgm_idx，
-- 并以最新摘要的 summary_through_sequence 隔离活跃上下文，按命中次数与新旧排序。
WITH latest_summary AS (
    SELECT summary_through_sequence
    FROM messages
    WHERE user_id = sqlc.arg(user_id) AND is_summary
    ORDER BY sequence DESC LIMIT 1
)
SELECT m.id, m.role, m.sequence, m.created_at,
    ((length(lower(chat_message_text(m.content, m.role))) - length(replace(lower(chat_message_text(m.content, m.role)), lower(sqlc.arg(keyword)::text), ''))) / length(sqlc.arg(keyword)::text))::bigint AS keyword_hits,
    substring(
        chat_message_text(m.content, m.role)
        FROM greatest(1, strpos(lower(chat_message_text(m.content, m.role)), lower(sqlc.arg(keyword)::text)) - 200)
        FOR greatest(600, length(sqlc.arg(keyword)::text) + 400)
    )::text AS excerpt
FROM messages AS m
WHERE m.user_id = sqlc.arg(user_id)
  AND m.visible
  AND m.sequence <= coalesce((SELECT summary_through_sequence FROM latest_summary), 0)
  AND chat_message_text(m.content, m.role) ILIKE sqlc.arg(pattern)::text
  AND (sqlc.arg(speaker)::text = 'any'
    OR (sqlc.arg(speaker)::text = 'user' AND m.role = 'user')
    OR (sqlc.arg(speaker)::text = 'main' AND m.role <> 'user'))
  AND (sqlc.narg(since)::timestamptz IS NULL OR m.created_at >= sqlc.narg(since)::timestamptz)
  AND (sqlc.narg(until)::timestamptz IS NULL OR m.created_at <= sqlc.narg(until)::timestamptz)
ORDER BY keyword_hits DESC, m.sequence DESC, m.id DESC
LIMIT sqlc.arg(limit_count)::integer;

-- name: ListArchivedMessages :many
-- 时间浏览：无关键词时按 sequence 倒序列举归档可见对话（走 messages_agent_sequence_idx），支持 since/until 与发言方筛选。
WITH latest_summary AS (
    SELECT summary_through_sequence
    FROM messages
    WHERE user_id = sqlc.arg(user_id) AND is_summary
    ORDER BY sequence DESC LIMIT 1
)
SELECT m.id, m.role, m.sequence, m.created_at,
    left(chat_message_text(m.content, m.role), 600)::text AS excerpt
FROM messages AS m
WHERE m.user_id = sqlc.arg(user_id)
  AND m.visible
  AND m.sequence <= coalesce((SELECT summary_through_sequence FROM latest_summary), 0)
  AND chat_message_text(m.content, m.role) <> ''
  AND (sqlc.arg(speaker)::text = 'any'
    OR (sqlc.arg(speaker)::text = 'user' AND m.role = 'user')
    OR (sqlc.arg(speaker)::text = 'main' AND m.role <> 'user'))
  AND (sqlc.narg(since)::timestamptz IS NULL OR m.created_at >= sqlc.narg(since)::timestamptz)
  AND (sqlc.narg(until)::timestamptz IS NULL OR m.created_at <= sqlc.narg(until)::timestamptz)
ORDER BY m.sequence DESC, m.id DESC
LIMIT sqlc.arg(limit_count)::integer;

-- name: GetArchivedMessage :one
-- 按 ID 读回一条已归档的可见对话原文；只限当前用户且不越过最新压缩水位线。
WITH latest_summary AS (
    SELECT summary_through_sequence
    FROM messages
    WHERE user_id = sqlc.arg(user_id) AND is_summary
    ORDER BY sequence DESC LIMIT 1
)
SELECT m.id, m.role, m.sequence, m.created_at,
    chat_message_text(m.content, m.role)::text AS body,
    coalesce(m.content -> 'parts', '[]'::jsonb)::jsonb AS parts
FROM messages AS m
WHERE m.user_id = sqlc.arg(user_id)
  AND m.id = sqlc.arg(message_id)
  AND m.visible
  AND m.sequence <= coalesce((SELECT summary_through_sequence FROM latest_summary), 0)
  AND chat_message_text(m.content, m.role) <> '';

-- name: GetArchivedMessageBySequence :one
-- 按 sequence 读回一条已归档的可见对话原文；只限当前用户且不越过最新压缩水位线。
WITH latest_summary AS (
    SELECT summary_through_sequence
    FROM messages
    WHERE user_id = sqlc.arg(user_id) AND is_summary
    ORDER BY sequence DESC LIMIT 1
)
SELECT m.id, m.role, m.sequence, m.created_at,
    chat_message_text(m.content, m.role)::text AS body,
    coalesce(m.content -> 'parts', '[]'::jsonb)::jsonb AS parts
FROM messages AS m
WHERE m.user_id = sqlc.arg(user_id)
  AND m.sequence = sqlc.arg(sequence)::bigint
  AND m.visible
  AND m.sequence <= coalesce((SELECT summary_through_sequence FROM latest_summary), 0)
  AND chat_message_text(m.content, m.role) <> '';

-- name: ListArchivedContextBefore :many
-- 读取锚点之前最近的 N 条归档可见对话（按 sequence 倒序取，调用方反转为时间正序）。
SELECT m.id, m.role, m.sequence, m.created_at,
    chat_message_text(m.content, m.role)::text AS body,
    coalesce(m.content -> 'parts', '[]'::jsonb)::jsonb AS parts
FROM messages AS m
WHERE m.user_id = sqlc.arg(user_id)
  AND m.visible
  AND m.sequence < sqlc.arg(anchor_sequence)::bigint
  AND chat_message_text(m.content, m.role) <> ''
ORDER BY m.sequence DESC
LIMIT sqlc.arg(limit_count)::integer;

-- name: ListArchivedContextAfter :many
-- 读取锚点之后至归档水位线为止最近的 N 条可见对话（时间正序）。
WITH latest_summary AS (
    SELECT summary_through_sequence
    FROM messages
    WHERE user_id = sqlc.arg(user_id) AND is_summary
    ORDER BY sequence DESC LIMIT 1
)
SELECT m.id, m.role, m.sequence, m.created_at,
    chat_message_text(m.content, m.role)::text AS body,
    coalesce(m.content -> 'parts', '[]'::jsonb)::jsonb AS parts
FROM messages AS m
WHERE m.user_id = sqlc.arg(user_id)
  AND m.visible
  AND m.sequence > sqlc.arg(anchor_sequence)::bigint
  AND m.sequence <= coalesce((SELECT summary_through_sequence FROM latest_summary), 0)
  AND chat_message_text(m.content, m.role) <> ''
ORDER BY m.sequence ASC
LIMIT sqlc.arg(limit_count)::integer;

-- name: GetArchivedPrevVisibleSequence :one
-- 查找指定归档消息之前最近一条可见对话的 sequence，用来界定本轮中间工具过程的起始边界。
SELECT m.sequence
FROM messages AS m
WHERE m.user_id = sqlc.arg(user_id)
  AND m.visible
  AND m.sequence < sqlc.arg(before_sequence)::bigint
  AND chat_message_text(m.content, m.role) <> ''
ORDER BY m.sequence DESC
LIMIT 1;

-- name: ListArchivedProcessInRange :many
-- 读取指定归档区间内的工具调用与工具回执（按 sequence 正序，严格限制在最新归档水位线内）。
WITH latest_summary AS (
    SELECT summary_through_sequence
    FROM messages
    WHERE user_id = sqlc.arg(user_id) AND is_summary
    ORDER BY sequence DESC LIMIT 1
)
SELECT m.id, m.role, m.sequence, m.created_at, m.content
FROM messages AS m
WHERE m.user_id = sqlc.arg(user_id)
  AND NOT m.generating
  AND NOT m.is_summary
  AND m.sequence > sqlc.arg(after_sequence)::bigint
  AND m.sequence <= least(sqlc.arg(through_sequence)::bigint, coalesce((SELECT summary_through_sequence FROM latest_summary), 0))
  AND (
    m.role = 'tool'
    OR (m.role = 'assistant' AND jsonb_array_length(coalesce(m.content -> 'tool_calls', '[]'::jsonb)) > 0)
  )
ORDER BY m.sequence ASC
LIMIT 200;

-- name: GetArchivedToolMessageBySequence :one
-- 按 sequence 读回单条已归档的工具回执原文；只限当前用户且不越过最新压缩水位线。
WITH latest_summary AS (
    SELECT summary_through_sequence
    FROM messages
    WHERE user_id = sqlc.arg(user_id) AND is_summary
    ORDER BY sequence DESC LIMIT 1
)
SELECT m.id, m.sequence, m.created_at, m.content
FROM messages AS m
WHERE m.user_id = sqlc.arg(user_id)
  AND m.sequence = sqlc.arg(sequence)::bigint
  AND m.role = 'tool'
  AND NOT m.generating
  AND NOT m.is_summary
  AND m.sequence <= coalesce((SELECT summary_through_sequence FROM latest_summary), 0);
