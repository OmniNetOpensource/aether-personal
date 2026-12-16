-- 本文件提供用户加密站点凭据与 Agent 待填凭据请求的读写查询；列表查询绝不返回密码密文。

-- name: ListUserCredentials :many
-- 列出用户的全部已保存凭据元数据，按最近更新时间倒序排列。
SELECT id, site, site_name, username, created_at, updated_at
FROM user_credentials
WHERE user_id = $1
ORDER BY updated_at DESC, id DESC;

-- name: ListUserCredentialsBySite :many
-- 按归一化站点标识列出用户的已保存账号，供 Agent 查询和登录卡片选用。
SELECT id, site, site_name, username, created_at, updated_at
FROM user_credentials
WHERE user_id = $1 AND site = $2
ORDER BY updated_at DESC, id DESC;

-- name: GetUserCredential :one
-- 读取单条凭据含密文，仅用于后端沙箱旁路代填或修改时核对归属。
SELECT id, user_id, site, site_name, username, password_ciphertext, created_at, updated_at
FROM user_credentials
WHERE id = $1 AND user_id = $2;

-- name: GetCredentialAccountForRequest :one
-- 提交时按请求的站点重新核对账号归属，持有行锁直到回执写入，无需读取密码密文。
SELECT id, username
FROM user_credentials
WHERE id = $1 AND user_id = $2 AND site = $3
FOR SHARE;

-- name: FindUserCredentialIDBySiteUsername :one
-- 在写入前查找同站点同账号是否已存在，以便复用原主键保持 AES-GCM AAD 一致。
SELECT id
FROM user_credentials
WHERE user_id = $1 AND site = $2 AND username = $3;

-- name: InsertUserCredential :one
-- 以调用方生成的主键写入新凭据，确保 AAD 与主键严格对应。
INSERT INTO user_credentials (id, user_id, site, site_name, username, password_ciphertext)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING id, site, site_name, username, created_at, updated_at;

-- name: UpdateUserCredentialPassword :one
-- 更新密码时保留账号原有的站点展示名。
UPDATE user_credentials
SET password_ciphertext = $3, updated_at = now()
WHERE id = $1 AND user_id = $2
RETURNING id, site, site_name, username, created_at, updated_at;

-- name: DeleteUserCredential :execrows
-- 删除用户指定的一条已保存凭据，返回受影响行数以区分不存在。
DELETE FROM user_credentials
WHERE id = $1 AND user_id = $2;

-- name: InsertCredentialRequest :exec
-- 在发布助手回复的同一事务中登记登录请求，账号列表仅在推送给本人时读取。
INSERT INTO credential_requests (user_id, site, site_name, reason, message_id, status)
VALUES ($1, $2, $3, $4, $5, 'pending');

-- name: GetPendingCredentialRequest :one
-- 按部分唯一索引点查当前用户唯一的 pending 凭据请求，无待处理请求时返回 pgx.ErrNoRows。
SELECT id, site, site_name, reason, created_at, message_id
FROM credential_requests
WHERE user_id = $1 AND status = 'pending';

-- name: ResolveCredentialRequest :one
-- 原子地将指定 pending 请求推进到终态（submitted 或 cancelled），并发重复提交时返回 pgx.ErrNoRows。
UPDATE credential_requests
SET status = $3, resolved_at = now()
WHERE id = $1 AND user_id = $2 AND status = 'pending'
RETURNING id, site, site_name, reason, status, created_at, resolved_at;
