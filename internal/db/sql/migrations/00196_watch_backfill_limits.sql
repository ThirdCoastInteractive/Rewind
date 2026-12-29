-- +goose Up
-- Optional bounds for a follow's first backfill scan. NULL means that bound
-- is unset. Later scans still archive new uploads.
ALTER TABLE watched_channels
    ADD COLUMN backfill_max_videos INTEGER,
    ADD COLUMN backfill_max_bytes BIGINT,
    ADD COLUMN backfill_since TIMESTAMPTZ;

ALTER TABLE watched_channels
    ADD CONSTRAINT watched_channels_backfill_max_videos_check
        CHECK (backfill_max_videos IS NULL OR backfill_max_videos >= 1),
    ADD CONSTRAINT watched_channels_backfill_max_bytes_check
        CHECK (backfill_max_bytes IS NULL OR backfill_max_bytes >= 1);

-- +goose Down
ALTER TABLE watched_channels
    DROP CONSTRAINT IF EXISTS watched_channels_backfill_max_videos_check,
    DROP CONSTRAINT IF EXISTS watched_channels_backfill_max_bytes_check;
ALTER TABLE watched_channels
    DROP COLUMN IF EXISTS backfill_since,
    DROP COLUMN IF EXISTS backfill_max_bytes,
    DROP COLUMN IF EXISTS backfill_max_videos;
