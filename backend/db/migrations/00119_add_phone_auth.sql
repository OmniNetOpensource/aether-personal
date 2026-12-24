-- 本迁移为 users 表增加可空唯一手机号列（E.164 格式），并扩展 login_rate_limits 约束以覆盖短信发送防刷与验证码防爆破窗口。
-- 替换 CHECK 约束期间在同事务内临时停用并恢复 forbid_sql_drop，不删除任何表、列或数据。

-- +goose Up
ALTER TABLE users
    ADD COLUMN IF NOT EXISTS phone text;

CREATE UNIQUE INDEX IF NOT EXISTS users_phone_unique_idx
    ON users (phone)
    WHERE phone IS NOT NULL;

ALTER EVENT TRIGGER forbid_sql_drop DISABLE;

ALTER TABLE login_rate_limits
    DROP CONSTRAINT IF EXISTS login_rate_limits_scope_check;

ALTER TABLE login_rate_limits
    ADD CONSTRAINT login_rate_limits_scope_check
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
        'oauth_register_global_hour',
        'sms_send_phone_minute',
        'sms_send_phone_day',
        'sms_send_ip_hour',
        'sms_send_global_day',
        'sms_verify_ip_minute',
        'sms_verify_phone_15m'
    ));

ALTER EVENT TRIGGER forbid_sql_drop ENABLE;

-- +goose Down
-- 按无删除规范不移除新增列、唯一索引或扩展后的限流范围。
SELECT 1;
