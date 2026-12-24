-- 本文件是用户认证的查询集合：用户名与密码注册/登录、手机号验证码建号与绑定、自助改名改密、会话创建与续期，以及跨实例认证限流（sqlc 据此生成代码）。

-- name: CreateUserWithPassword :one
INSERT INTO users (username, password_hash)
VALUES ($1, $2)
RETURNING id;

-- name: CreateUserWithPhone :one
INSERT INTO users (username, password_hash, phone)
VALUES ($1, '', $2)
RETURNING id;

-- name: GetUserByPhone :one
SELECT id, username, phone
FROM users
WHERE phone = $1;

-- name: UpdateUserPhone :exec
UPDATE users
SET phone = $2
WHERE id = $1;

-- name: UpsertDevUser :one
-- 本地 dev 一键登录复用固定测试账号，首次启动自动创建。
INSERT INTO users (username, password_hash)
VALUES ($1, $2)
ON CONFLICT (username) DO UPDATE SET username = EXCLUDED.username
RETURNING id;

-- name: GetUserByUsername :one
SELECT id, username, password_hash
FROM users
WHERE username = $1;

-- name: GetUserAuthForUpdate :one
-- 修改用户名或密码前加行锁，防止并发改密绕过当前密码校验。
SELECT username, password_hash
FROM users
WHERE id = $1
FOR UPDATE;

-- name: UpdateUserCredentials :exec
UPDATE users
SET username = $2,
    password_hash = $3
WHERE id = $1;

-- name: CreateSession :exec
INSERT INTO sessions (user_id, token_hash, expires_at)
VALUES ($1, $2, now() + interval '30 days');

-- name: GetActiveSession :one
SELECT
    sessions.id,
    sessions.user_id,
    users.username,
    users.phone,
    (users.password_hash <> '') AS has_password
FROM sessions
JOIN users ON users.id = sessions.user_id
WHERE sessions.token_hash = $1 AND sessions.expires_at > now();

-- name: ExtendSession :exec
-- 剩余不足 29 天（距上次延期超过一天）才写库。
UPDATE sessions
SET expires_at = now() + interval '30 days'
WHERE id = $1 AND expires_at < now() + interval '29 days';

-- name: DeleteSession :exec
DELETE FROM sessions WHERE id = $1;

-- name: UseLoginRateLimit :execrows
-- 原子占用一个窗口名额，未过期且已满时不更新；IP 和用户名只保存哈希。
INSERT INTO login_rate_limits (scope, key_hash, attempts)
VALUES (sqlc.arg(scope), sqlc.arg(key_hash), 1)
ON CONFLICT (scope, key_hash) DO UPDATE
SET attempts = CASE WHEN login_rate_limits.window_started_at <= now() - sqlc.arg(window_seconds)::integer * interval '1 second'
        THEN 1 ELSE login_rate_limits.attempts + 1 END,
    window_started_at = CASE WHEN login_rate_limits.window_started_at <= now() - sqlc.arg(window_seconds)::integer * interval '1 second'
        THEN now() ELSE login_rate_limits.window_started_at END
WHERE login_rate_limits.attempts < sqlc.arg(max_attempts)::integer
    OR login_rate_limits.window_started_at <= now() - sqlc.arg(window_seconds)::integer * interval '1 second';

-- name: DeleteExpiredLoginRateLimits :exec
-- 最长窗口为一天；清理超过两天的记录不会改变任何有效计数。
DELETE FROM login_rate_limits WHERE window_started_at < now() - interval '2 days';

-- name: BindMediaSession :exec
-- 同一登录的多个标签页使用同一附件凭证，重复启动无需改写。
UPDATE sessions SET media_token_hash = sqlc.arg(hash)::bytea
WHERE id = $1 AND media_token_hash IS DISTINCT FROM sqlc.arg(hash)::bytea;

-- name: MediaSessionUser :one
SELECT user_id FROM sessions WHERE media_token_hash = sqlc.arg(hash)::bytea AND expires_at > now();
