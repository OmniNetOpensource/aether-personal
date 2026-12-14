-- 本文件提供聊天共享文件与图片列表的分页查询，按消息时间倒序与消息内附件顺序展开，始终限定为当前登录用户的可见主对话消息。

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
  AND m.role IN ('user', 'tool', 'assistant')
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

-- name: SaveWorkspaceUpload :exec
-- 上传完成后才登记，名字与大小来自沙箱探查，模型只能引用。
INSERT INTO workspace_uploads (user_id, source, name, size, mime_type) VALUES ($1,$2,$3,$4,$5);

-- name: ResolveWorkspaceFiles :many
-- 按引用顺序批量读取，跨用户和不存在的引用均不可见。
SELECT u.source, u.name, u.size, u.mime_type FROM workspace_uploads u
WHERE u.user_id = $1 AND u.source = ANY(sqlc.arg(sources)::text[])
ORDER BY array_position(sqlc.arg(sources)::text[], u.source);
