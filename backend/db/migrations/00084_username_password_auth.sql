-- 将终端用户认证从邮箱验证码切换为用户名 + 密码：重命名 users.email 为 username、增加 password_hash、移除 login_codes 并更新认证限流范围。

-- +goose Up
ALTER TABLE users RENAME COLUMN email TO username;
ALTER TABLE users ADD COLUMN password_hash text NOT NULL DEFAULT '';
ALTER TABLE users ALTER COLUMN password_hash DROP DEFAULT;

DROP TABLE login_codes;

DELETE FROM login_rate_limits
WHERE scope IN ('mail_email_day', 'mail_global_minute', 'mail_global_day');

ALTER TABLE login_rate_limits DROP CONSTRAINT login_rate_limits_scope_check;
ALTER TABLE login_rate_limits ADD CONSTRAINT login_rate_limits_scope_check
    CHECK (scope IN (
        'challenge_global',
        'challenge_ip_minute',
        'challenge_ip_hour',
        'register_ip_hour',
        'register_global_minute',
        'register_global_day',
        'login_ip_minute',
        'login_username_15m',
        'oauth_register_ip_hour',
        'oauth_register_global_hour'
    ));

-- +goose Down
DELETE FROM login_rate_limits
WHERE scope IN (
    'register_ip_hour',
    'register_global_minute',
    'register_global_day',
    'login_ip_minute',
    'login_username_15m'
);

ALTER TABLE login_rate_limits DROP CONSTRAINT login_rate_limits_scope_check;
ALTER TABLE login_rate_limits ADD CONSTRAINT login_rate_limits_scope_check
    CHECK (scope IN (
        'challenge_global',
        'challenge_ip_minute',
        'challenge_ip_hour',
        'mail_email_day',
        'mail_global_minute',
        'mail_global_day',
        'oauth_register_ip_hour',
        'oauth_register_global_hour'
    ));

CREATE TABLE login_codes (
    email text PRIMARY KEY,
    code_hash bytea NOT NULL,
    attempts integer NOT NULL DEFAULT 0,
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE users DROP COLUMN password_hash;
ALTER TABLE users RENAME COLUMN username TO email;
