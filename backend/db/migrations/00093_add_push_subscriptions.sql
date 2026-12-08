-- 新增 Web Push 设备订阅表，按设备唯一 endpoint 关联用户，支持同账号多设备推送与换号覆盖归属。

-- +goose Up
CREATE TABLE push_subscriptions (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    endpoint text NOT NULL UNIQUE,
    p256dh text NOT NULL,
    auth text NOT NULL,
    user_agent text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX push_subscriptions_user_id_idx
    ON push_subscriptions (user_id, updated_at DESC);

-- +goose Down
DROP TABLE push_subscriptions;
