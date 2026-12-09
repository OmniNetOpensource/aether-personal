-- +goose Up
CREATE TABLE analytics_events (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    session_id text NOT NULL,
    event_name text NOT NULL,
    surface text NOT NULL CHECK (surface IN ('pwa', 'web')),
    device text NOT NULL CHECK (device IN ('mobile', 'desktop')),
    properties jsonb NOT NULL DEFAULT '{}'::jsonb,
    occurred_at timestamptz NOT NULL,
    received_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX analytics_events_occurred_idx
    ON analytics_events (occurred_at DESC);

CREATE INDEX analytics_events_user_occurred_idx
    ON analytics_events (user_id, occurred_at DESC);

-- +goose Down
DROP TABLE analytics_events;
