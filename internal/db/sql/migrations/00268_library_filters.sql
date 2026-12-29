-- +goose NO TRANSACTION
-- +goose Up
-- The partial full-text index is expensive to walk for a filter without text.
CREATE INDEX CONCURRENTLY IF NOT EXISTS videos_playable_listing_idx
    ON videos (created_at DESC, id)
    WHERE deleted_at IS NULL AND media <> 'metadata';

-- Test presence without decompressing the entire transcript collection.
CREATE INDEX CONCURRENTLY IF NOT EXISTS video_transcripts_nonblank_idx
    ON video_transcripts (video_id) WHERE btrim(text) <> '';

CREATE INDEX CONCURRENTLY IF NOT EXISTS context_windows_coverage_idx
    ON context_windows (video_id, start_ts, end_ts) WHERE NOT stale AND kind <> 'short';

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS context_windows_coverage_idx;
DROP INDEX CONCURRENTLY IF EXISTS video_transcripts_nonblank_idx;
DROP INDEX CONCURRENTLY IF EXISTS videos_playable_listing_idx;
