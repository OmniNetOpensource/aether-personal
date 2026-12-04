-- +goose Up
CREATE TABLE user_credentials (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    site text NOT NULL,
    site_name text NOT NULL,
    username text NOT NULL,
    password_ciphertext bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (user_id, site, username)
);

CREATE INDEX user_credentials_user_site_idx ON user_credentials (user_id, site, updated_at DESC);

CREATE TABLE credential_requests (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    site text NOT NULL,
    site_name text NOT NULL,
    reason text NOT NULL,
    status text NOT NULL CHECK (status IN ('pending', 'submitted', 'cancelled', 'superseded')),
    created_at timestamptz NOT NULL DEFAULT now(),
    resolved_at timestamptz
);

CREATE UNIQUE INDEX credential_requests_one_pending_per_user_idx
    ON credential_requests (user_id)
    WHERE status = 'pending';

CREATE INDEX credential_requests_user_created_idx
    ON credential_requests (user_id, created_at DESC);

-- +goose Down
DROP TABLE credential_requests;
DROP TABLE user_credentials;
