-- +goose Up
CREATE TABLE form_requests (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    title text NOT NULL,
    description text NOT NULL DEFAULT '',
    submit_label text NOT NULL DEFAULT '',
    fields jsonb NOT NULL,
    status text NOT NULL CHECK (status IN ('pending', 'submitted', 'cancelled', 'superseded')),
    created_at timestamptz NOT NULL DEFAULT now(),
    resolved_at timestamptz
);

CREATE UNIQUE INDEX form_requests_one_pending_per_user_idx
    ON form_requests (user_id)
    WHERE status = 'pending';

CREATE INDEX form_requests_user_created_idx
    ON form_requests (user_id, created_at DESC);

-- +goose Down
DROP TABLE form_requests;
