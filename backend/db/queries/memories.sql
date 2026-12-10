-- 本文件按用户只读查询虚拟记忆文件，供主代理按需读取、采集分流参考与管理看板观测使用；记忆写入由离线提炼任务维护。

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
