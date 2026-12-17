-- 本文件按用户读写个人 Wiki 页面（wiki_pages），供主代理按需读写、采集分流参考与管理看板只读观测使用。

-- name: LockUserWiki :exec
-- 事务内持有，提交或回滚时释放：串行化同一用户的 Wiki 写操作，防止并发读改写互相覆盖。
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

-- name: UpdateWikiPage :exec
UPDATE wiki_pages
SET content = $3, updated_at = now()
WHERE user_id = $1 AND path = $2;

-- name: RenameWikiPath :execrows
UPDATE wiki_pages
SET path = sqlc.arg(new_path)::text || substr(path, length(sqlc.arg(old_path)::text) + 1),
    updated_at = now()
WHERE user_id = sqlc.arg(user_id)
  AND (path = sqlc.arg(old_path)::text OR starts_with(path, sqlc.arg(old_path)::text || '/'));

-- name: DeleteWikiPath :execrows
DELETE FROM wiki_pages
WHERE user_id = $1
  AND (path = $2 OR starts_with(path, $2::text || '/'));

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
