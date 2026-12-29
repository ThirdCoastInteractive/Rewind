-- +goose Up
ALTER TABLE watched_channels
  ADD COLUMN IF NOT EXISTS capture text NOT NULL DEFAULT 'media';
ALTER TABLE watched_channels DROP CONSTRAINT IF EXISTS watched_channels_capture_check;
ALTER TABLE watched_channels ADD CONSTRAINT watched_channels_capture_check
  CHECK (capture IN ('media','catalog'));
-- +goose Down
ALTER TABLE watched_channels DROP CONSTRAINT IF EXISTS watched_channels_capture_check;
ALTER TABLE watched_channels DROP COLUMN IF EXISTS capture;
