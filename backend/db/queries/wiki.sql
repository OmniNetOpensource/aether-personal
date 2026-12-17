-- 本文件按用户读写个人 Wiki 页面（wiki_pages），供主代理按需读取与在线追加、采集分流参考与管理看板只读观测使用；整理、改写与删除由本机定时 Dreaming 完成。

-- name: LockUserWiki :exec
-- 事务内持有，提交或回滚时释放：串行化同一用户的 Wiki 写操作，防止并发追加与离线 Dreaming 覆盖冲突。
SELECT pg_advisory_xact_lock(hashtextextended('wiki:' || sqlc.arg(user_id)::uuid::text, 0));

-- name: ListWikiPages :many
SELECT path, char_length(content)::bigint AS chars, octet_length(content)::bigint AS bytes, updated_at
FROM wiki_pages
WHERE user_id = $1
ORDER BY path;

-- name: GetWikiPage :one
SELECT content FROM wiki_pages WHERE user_id = $1 AND path = $2;

-- name: UpsertWikiPage :exec
INSERT INTO wiki_pages (user_id, path, content, updated_at)
VALUES ($1, $2, $3, now())
ON CONFLICT (user_id, path) DO UPDATE
SET content = EXCLUDED.content,
    updated_at = now();

-- name: ListAdminWikiPages :many
-- 管理看板只读清单：按路径排序返回单页字符数、字节数与最近更新时间。
SELECT path, char_length(content)::bigint AS chars, octet_length(content)::bigint AS bytes, updated_at
FROM wiki_pages
WHERE user_id = $1
ORDER BY path;

-- name: GetAdminWikiPage :one
-- 管理看板只读单页详情：返回正文及字符数、字节数与更新时间。
SELECT path, content, char_length(content)::bigint AS chars, octet_length(content)::bigint AS bytes, updated_at
FROM wiki_pages
WHERE user_id = $1 AND path = $2;
