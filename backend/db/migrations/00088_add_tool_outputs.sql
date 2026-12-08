-- +goose Up
CREATE TABLE tool_outputs (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    step_id uuid REFERENCES steps(id) ON DELETE CASCADE,
    tool_call_id text NOT NULL,
    tool_name text NOT NULL,
    content text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX tool_outputs_user_created_idx ON tool_outputs (user_id, created_at DESC);

-- +goose Down
DROP TABLE tool_outputs;
