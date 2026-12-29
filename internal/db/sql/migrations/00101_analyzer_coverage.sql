-- +goose Up
ALTER TABLE videos ADD COLUMN IF NOT EXISTS transcript_coverage real NOT NULL DEFAULT 0;
-- +goose Down
ALTER TABLE videos DROP COLUMN IF EXISTS transcript_coverage;
