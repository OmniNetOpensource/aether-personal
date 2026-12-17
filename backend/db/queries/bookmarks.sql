-- 本文件提供用户收藏架读写与 Agent 只读收藏架检索查询，所有查询始终按当前用户隔离。

-- name: CreateBookmark :one
-- 先校验目标消息属于当前用户且为可见助手正文，再幂等写入收藏记录；并发重复写保留原收藏时间，无效消息返回 pgx.ErrNoRows。
WITH target AS (
    SELECT m.id, m.user_id
    FROM messages AS m
    WHERE m.id = sqlc.arg(message_id)
      AND m.user_id = sqlc.arg(user_id)
      AND m.visible
      AND NOT m.generating
      AND m.role = 'assistant'
      AND chat_message_text(m.content, m.role) <> ''
)
INSERT INTO bookmarks (user_id, message_id)
SELECT t.user_id, t.id FROM target AS t
ON CONFLICT (user_id, message_id) DO UPDATE SET created_at = bookmarks.created_at
RETURNING id, message_id, created_at;

-- name: DeleteBookmark :exec
-- 幂等取消当前用户对指定消息的收藏，不存在时同样静默成功。
DELETE FROM bookmarks
WHERE user_id = sqlc.arg(user_id)
  AND message_id = sqlc.arg(message_id);

-- name: ListBookmarks :many
-- 收藏架默认列表：按收藏主键 UUIDv7 倒序游标分页，多取一条探路判断是否存在下一页。
SELECT b.id, b.message_id, b.created_at AS bookmarked_at, m.created_at AS message_created_at,
    left(chat_message_text(m.content, m.role), 240)::text AS excerpt
FROM bookmarks AS b
JOIN messages AS m ON m.id = b.message_id AND m.user_id = b.user_id
WHERE b.user_id = sqlc.arg(user_id)
  AND b.id < sqlc.arg(before_id)::uuid
  AND m.visible
  AND m.role = 'assistant'
  AND chat_message_text(m.content, m.role) <> ''
ORDER BY b.id DESC
LIMIT 31;

-- name: SearchBookmarks :many
-- 收藏架关键词筛选：围绕命中词截取可读摘要，按收藏主键倒序游标分页。
SELECT b.id, b.message_id, b.created_at AS bookmarked_at, m.created_at AS message_created_at,
    substring(chat_message_text(m.content, m.role)
        FROM greatest(1, strpos(lower(chat_message_text(m.content, m.role)), lower(sqlc.arg(keyword)::text)) - 70)
        FOR greatest(240, length(sqlc.arg(keyword)::text) + 140))::text AS excerpt
FROM bookmarks AS b
JOIN messages AS m ON m.id = b.message_id AND m.user_id = b.user_id
WHERE b.user_id = sqlc.arg(user_id)
  AND b.id < sqlc.arg(before_id)::uuid
  AND m.visible
  AND m.role = 'assistant'
  AND chat_message_text(m.content, m.role) ILIKE sqlc.arg(pattern)::text
ORDER BY b.id DESC
LIMIT 31;

-- name: ListAgentBookmarks :many
-- Agent 浏览收藏架：不受归档压缩水位线限制，支持按收藏时间窗口与 UUIDv7 游标稳定翻页。
SELECT b.id, b.message_id, m.sequence, b.created_at AS bookmarked_at, m.created_at AS message_created_at,
    left(chat_message_text(m.content, m.role), 600)::text AS excerpt
FROM bookmarks AS b
JOIN messages AS m ON m.id = b.message_id AND m.user_id = b.user_id
WHERE b.user_id = sqlc.arg(user_id)
  AND m.visible
  AND m.role = 'assistant'
  AND chat_message_text(m.content, m.role) <> ''
  AND (sqlc.narg(since)::timestamptz IS NULL OR b.created_at >= sqlc.narg(since)::timestamptz)
  AND (sqlc.narg(until)::timestamptz IS NULL OR b.created_at <= sqlc.narg(until)::timestamptz)
  AND (sqlc.narg(cursor_id)::uuid IS NULL OR b.id < sqlc.narg(cursor_id)::uuid)
ORDER BY b.id DESC
LIMIT sqlc.arg(limit_count)::integer;

-- name: SearchAgentBookmarks :many
-- Agent 关键词检索收藏架：按命中次数与收藏主键倒序排列，并用复合游标 (keyword_hits, id) 无漏无重翻页。
WITH scored AS (
    SELECT b.id, b.message_id, m.sequence, b.created_at AS bookmarked_at, m.created_at AS message_created_at,
        ((length(lower(chat_message_text(m.content, m.role))) - length(replace(lower(chat_message_text(m.content, m.role)), lower(sqlc.arg(keyword)::text), ''))) / length(sqlc.arg(keyword)::text))::bigint AS keyword_hits,
        substring(
            chat_message_text(m.content, m.role)
            FROM greatest(1, strpos(lower(chat_message_text(m.content, m.role)), lower(sqlc.arg(keyword)::text)) - 200)
            FOR greatest(600, length(sqlc.arg(keyword)::text) + 400)
        )::text AS excerpt
    FROM bookmarks AS b
    JOIN messages AS m ON m.id = b.message_id AND m.user_id = b.user_id
    WHERE b.user_id = sqlc.arg(user_id)
      AND m.visible
      AND m.role = 'assistant'
      AND chat_message_text(m.content, m.role) ILIKE sqlc.arg(pattern)::text
      AND (sqlc.narg(since)::timestamptz IS NULL OR b.created_at >= sqlc.narg(since)::timestamptz)
      AND (sqlc.narg(until)::timestamptz IS NULL OR b.created_at <= sqlc.narg(until)::timestamptz)
)
SELECT id, message_id, sequence, bookmarked_at, message_created_at, keyword_hits, excerpt
FROM scored
WHERE sqlc.narg(cursor_id)::uuid IS NULL
   OR keyword_hits < sqlc.narg(cursor_hits)::bigint
   OR (keyword_hits = sqlc.narg(cursor_hits)::bigint AND id < sqlc.narg(cursor_id)::uuid)
ORDER BY keyword_hits DESC, id DESC
LIMIT sqlc.arg(limit_count)::integer;

-- name: GetAgentBookmarkByID :one
-- 按收藏 ID 读取完整收藏正文与附件元数据。
SELECT b.id, b.message_id, m.sequence, m.role, b.created_at AS bookmarked_at, m.created_at AS message_created_at,
    chat_message_text(m.content, m.role)::text AS body,
    coalesce(m.content -> 'parts', '[]'::jsonb)::jsonb AS parts
FROM bookmarks AS b
JOIN messages AS m ON m.id = b.message_id AND m.user_id = b.user_id
WHERE b.user_id = sqlc.arg(user_id)
  AND b.id = sqlc.arg(bookmark_id)
  AND m.visible
  AND m.role = 'assistant'
  AND chat_message_text(m.content, m.role) <> '';

-- name: GetAgentBookmarkByMessageID :one
-- 按原消息 ID 读取完整收藏正文与附件元数据，确保只读取当前用户已收藏的消息。
SELECT b.id, b.message_id, m.sequence, m.role, b.created_at AS bookmarked_at, m.created_at AS message_created_at,
    chat_message_text(m.content, m.role)::text AS body,
    coalesce(m.content -> 'parts', '[]'::jsonb)::jsonb AS parts
FROM bookmarks AS b
JOIN messages AS m ON m.id = b.message_id AND m.user_id = b.user_id
WHERE b.user_id = sqlc.arg(user_id)
  AND b.message_id = sqlc.arg(message_id)
  AND m.visible
  AND m.role = 'assistant'
  AND chat_message_text(m.content, m.role) <> '';

-- name: ListVisibleContextBefore :many
-- 读取锚点之前的最近 N 条可见对话（不限归档水位线，按 sequence 倒序取，调用方反转为时间正序）。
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

-- name: ListVisibleContextAfter :many
-- 读取锚点之后的最近 N 条可见对话（不限归档水位线，按时间正序）。
SELECT m.id, m.role, m.sequence, m.created_at,
    chat_message_text(m.content, m.role)::text AS body,
    coalesce(m.content -> 'parts', '[]'::jsonb)::jsonb AS parts
FROM messages AS m
WHERE m.user_id = sqlc.arg(user_id)
  AND m.visible
  AND m.sequence > sqlc.arg(anchor_sequence)::bigint
  AND chat_message_text(m.content, m.role) <> ''
ORDER BY m.sequence ASC
LIMIT sqlc.arg(limit_count)::integer;
