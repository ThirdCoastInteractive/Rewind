-- +goose NO TRANSACTION
-- +goose Up
-- These background polls often have no qualifying rows.
CREATE INDEX CONCURRENTLY IF NOT EXISTS videos_missing_remote_thumbnail_idx
    ON videos(updated_at)
    WHERE video_path LIKE 'org/%' AND (thumbnail_path IS NULL OR btrim(thumbnail_path) = '');

CREATE INDEX CONCURRENTLY IF NOT EXISTS stitch_jobs_timing_retry_idx
    ON stitch_jobs(updated_at DESC,id)
    WHERE status='error' AND COALESCE(render_kind,'export')='export'
      AND attempts BETWEEN 1 AND 4 AND superseded_at IS NULL AND file_deleted_at IS NULL
      AND (starts_with(last_error,'censor preflight: unconfirmed source timing (')
        OR starts_with(last_error,'censor preflight: missing word timing ('));

CREATE INDEX CONCURRENTLY IF NOT EXISTS stitch_jobs_missing_settings_idx
    ON stitch_jobs(created_at,id)
    WHERE status='ready' AND COALESCE(render_kind,'export')='export'
      AND output_settings_hash IS NULL AND retention_reason NOT LIKE 'legacy settings unavailable%';

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS stitch_jobs_missing_settings_idx;
DROP INDEX CONCURRENTLY IF EXISTS stitch_jobs_timing_retry_idx;
DROP INDEX CONCURRENTLY IF EXISTS videos_missing_remote_thumbnail_idx;
