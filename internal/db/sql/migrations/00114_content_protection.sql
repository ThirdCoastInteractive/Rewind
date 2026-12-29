-- +goose Up
-- Age purge skips a video when that video or its channel is marked protected.
ALTER TABLE videos ADD COLUMN IF NOT EXISTS protected boolean NOT NULL DEFAULT false;
ALTER TABLE channels ADD COLUMN IF NOT EXISTS protected boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE videos DROP COLUMN IF EXISTS protected;
ALTER TABLE channels DROP COLUMN IF EXISTS protected;
