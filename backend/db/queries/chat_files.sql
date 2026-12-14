-- 本文件提供聊天共享文件与图片列表分页与单张图片的会话授权查询，按消息时间倒序与消息内附件顺序展开，始终限定为当前登录用户的可见主对话消息。

-- name: ListChatFiles :many
-- 多取一条判断是否还有下一页；结合 (message_id, part_index) 复合游标确保单条多附件消息截断时不漏项也不重复。
SELECT
    m.id AS message_id,
    p.part_index::integer AS part_index,
    m.role,
    m.created_at,
    (p.part ->> 'type')::text AS kind,
    coalesce(p.part -> (p.part ->> 'type') ->> 'name', '')::text AS name,
    coalesce(p.part -> (p.part ->> 'type') ->> 'storage_url', '')::text AS storage_url,
    coalesce((p.part -> (p.part ->> 'type') ->> 'size')::bigint, 0)::bigint AS size,
    coalesce(p.part -> (p.part ->> 'type') ->> 'mime_type', '')::text AS mime_type
FROM messages AS m
CROSS JOIN LATERAL jsonb_array_elements(m.content -> 'parts') WITH ORDINALITY AS p(part, part_index)
WHERE m.user_id = sqlc.arg(user_id)
  AND m.visible
  AND m.role IN ('user', 'tool')
  AND (
      (m.content -> 'parts') @> '[{"type":"file"}]'::jsonb
      OR (m.content -> 'parts') @> '[{"type":"image"}]'::jsonb
  )
  AND (
      sqlc.arg(kind)::text = 'all'
      OR (sqlc.arg(kind)::text = 'file' AND (m.content -> 'parts') @> '[{"type":"file"}]'::jsonb)
      OR (sqlc.arg(kind)::text = 'image' AND (m.content -> 'parts') @> '[{"type":"image"}]'::jsonb)
  )
  AND m.id <= sqlc.arg(before_message_id)::uuid
  AND (
      m.id < sqlc.arg(before_message_id)::uuid
      OR p.part_index > sqlc.arg(before_part_index)::integer
  )
  AND (
      (sqlc.arg(kind)::text = 'all' AND p.part ->> 'type' IN ('file', 'image'))
      OR p.part ->> 'type' = sqlc.arg(kind)::text
  )
  AND (
      sqlc.arg(pattern)::text = ''
      OR coalesce(p.part -> (p.part ->> 'type') ->> 'name', '') ILIKE sqlc.arg(pattern)::text
  )
ORDER BY m.id DESC, p.part_index ASC
LIMIT 31;

-- name: GetSessionImage :one
-- 一次只读查询同时校验会话与可见消息。左连接保留有效会话，便于区分未登录和无权查看。
-- 共享列表的附件序号从 1 开始，JSON 数组下标从 0 开始。
SELECT s.user_id,
       coalesce(m.content -> 'parts' -> sqlc.arg(part_offset)::int -> 'image' ->> 'storage_url', '')::text AS storage_url,
       coalesce(m.content -> 'parts' -> sqlc.arg(part_offset)::int -> 'image' ->> 'mime_type', '')::text AS mime_type
FROM sessions AS s
LEFT JOIN messages AS m ON m.id = sqlc.arg(message_id)
    AND m.user_id = s.user_id AND m.visible AND m.role IN ('user', 'tool')
    AND m.content -> 'parts' -> sqlc.arg(part_offset)::int ->> 'type' = 'image'
WHERE s.token_hash = sqlc.arg(token_hash) AND s.expires_at > now();
