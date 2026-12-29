-- +goose Up
-- New installs keep registration closed. Existing rows are left as the admin set them.
ALTER TABLE instance_settings ALTER COLUMN registration_enabled SET DEFAULT FALSE;

-- One plaintext token, printed in the logs until the first admin redeems it.
CREATE TABLE setup_tokens (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    token TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- +goose Down
DROP TABLE IF EXISTS setup_tokens;
ALTER TABLE instance_settings ALTER COLUMN registration_enabled SET DEFAULT TRUE;
