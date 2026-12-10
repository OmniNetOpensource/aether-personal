-- 本文件按用户保存虚拟记忆文件，供主代理读写与采集分流参考使用，请求组装不自动加载记忆。

-- name: LockUserMemory :exec
-- 事务内持有，提交时释放：串行化同一用户的记忆修改，防并发读改写覆盖。
SELECT pg_advisory_xact_lock(hashtextextended('memory:' || sqlc.arg(user_id)::uuid::text, 0));

-- name: EnsureMemoryRoot :exec
INSERT INTO memory_files (user_id, path, content)
VALUES ($1, '/memories/memory.md', E'# Memory\n\n## 核心约定\n\n## 主题索引\n')
ON CONFLICT (user_id, path) DO NOTHING;

-- name: ListMemoryFiles :many
SELECT path, octet_length(content)::bigint AS bytes FROM memory_files
WHERE user_id = $1 ORDER BY path;

-- name: GetMemoryFile :one
SELECT content FROM memory_files WHERE user_id = $1 AND path = $2;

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

-- name: CreateMemoryFile :exec
INSERT INTO memory_files (user_id, path, content) VALUES ($1, $2, $3);

-- name: UpdateMemoryFile :exec
UPDATE memory_files SET content = $3, updated_at = now() WHERE user_id = $1 AND path = $2;

-- name: DeleteMemoryPath :exec
DELETE FROM memory_files WHERE user_id = $1
AND (path = $2 OR starts_with(path, $2::text || '/'));

-- name: RenameMemoryPath :exec
UPDATE memory_files
SET path = sqlc.arg(new_path)::text || substr(path, length(sqlc.arg(old_path)::text) + 1), updated_at = now()
WHERE user_id = sqlc.arg(user_id)
AND (path = sqlc.arg(old_path)::text OR starts_with(path, sqlc.arg(old_path)::text || '/'));
