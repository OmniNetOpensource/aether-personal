-- 本文件按用户读写虚拟记忆文件（Personal Wiki），供主代理按需读写、采集分流参考与管理看板只读观测使用。

-- name: LockUserMemory :exec
-- 事务内持有，提交或回滚时释放：串行化同一用户的记忆写操作，防止并发读改写互相覆盖。
SELECT pg_advisory_xact_lock(hashtextextended('memory:' || sqlc.arg(user_id)::uuid::text, 0));

-- name: ListMemoryFiles :many
SELECT path, char_length(content)::bigint AS chars, octet_length(content)::bigint AS bytes, updated_at
FROM memory_files
WHERE user_id = $1
ORDER BY path;

-- name: GetMemoryFile :one
SELECT content FROM memory_files WHERE user_id = $1 AND path = $2;

-- name: UpsertMemoryFile :exec
INSERT INTO memory_files (user_id, path, content, updated_at)
VALUES ($1, $2, $3, now())
ON CONFLICT (user_id, path) DO UPDATE
SET content = EXCLUDED.content,
    updated_at = now();

-- name: UpdateMemoryFile :exec
UPDATE memory_files
SET content = $3, updated_at = now()
WHERE user_id = $1 AND path = $2;

-- name: RenameMemoryPath :execrows
UPDATE memory_files
SET path = sqlc.arg(new_path)::text || substr(path, length(sqlc.arg(old_path)::text) + 1),
    updated_at = now()
WHERE user_id = sqlc.arg(user_id)
  AND (path = sqlc.arg(old_path)::text OR starts_with(path, sqlc.arg(old_path)::text || '/'));

-- name: DeleteMemoryPath :execrows
DELETE FROM memory_files
WHERE user_id = $1
  AND (path = $2 OR starts_with(path, $2::text || '/'));

-- name: ListAdminMemoryFiles :many
-- 管理看板只读清单：按路径排序返回单文件字符数、字节数与最近更新时间。
SELECT path, char_length(content)::bigint AS chars, octet_length(content)::bigint AS bytes, updated_at
FROM memory_files
WHERE user_id = $1
ORDER BY path;

-- name: GetAdminMemoryFile :one
-- 管理看板只读单文件详情：返回正文及字符数、字节数与更新时间。
SELECT path, content, char_length(content)::bigint AS chars, octet_length(content)::bigint AS bytes, updated_at
FROM memory_files
WHERE user_id = $1 AND path = $2;
