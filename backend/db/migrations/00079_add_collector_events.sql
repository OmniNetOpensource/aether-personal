-- 本文件新增通用外部消息采集令牌表与采集事件表：令牌仅存 SHA-256 哈希，事件按用户与外部键幂等落库，供每日 10:00 汇总唤醒 Main 与按需检索。
-- +goose Up
CREATE TABLE collector_tokens (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name text NOT NULL CHECK (btrim(name) <> ''),
    token_hash bytea NOT NULL UNIQUE,
    last_used_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX collector_tokens_user_id_idx ON collector_tokens (user_id, created_at DESC);

CREATE TABLE collector_events (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    source text NOT NULL CHECK (btrim(source) <> ''),
    app text NOT NULL DEFAULT '',
    channel text NOT NULL DEFAULT '',
    sender text NOT NULL DEFAULT '',
    body text NOT NULL DEFAULT '',
    metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
    external_id text NOT NULL CHECK (btrim(external_id) <> ''),
    occurred_at timestamptz NOT NULL,
    received_at timestamptz NOT NULL DEFAULT now(),
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'delivered')),
    delivered_at timestamptz,
    trigger_sequence bigint,
    UNIQUE (user_id, source, external_id)
);

CREATE INDEX collector_events_pending_idx
    ON collector_events (user_id, received_at, occurred_at, id)
    WHERE status = 'pending';

CREATE INDEX collector_events_user_occurred_idx
    ON collector_events (user_id, occurred_at DESC, id DESC);

-- +goose Down
DROP TABLE collector_events;
DROP TABLE collector_tokens;
