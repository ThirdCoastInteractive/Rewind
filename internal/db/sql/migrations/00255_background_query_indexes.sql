-- +goose NO TRANSACTION
-- +goose Up
-- Match the same normalization for canonical URLs and X/Twitter aliases.
CREATE INDEX CONCURRENTLY IF NOT EXISTS channels_normalized_url_idx
    ON channels (rtrim(replace(replace(lower(canonical_url), 'https://www.', 'https://'), 'http://www.', 'http://'), '/'))
    WHERE canonical_url <> '';

CREATE INDEX CONCURRENTLY IF NOT EXISTS ytdlp_logs_job_cursor_idx
    ON ytdlp_logs (job_id, id);

-- Retention walks live exports by project without reading render payloads.
CREATE INDEX CONCURRENTLY IF NOT EXISTS stitch_jobs_retention_idx
    ON stitch_jobs (project_id, created_at)
    WHERE status = 'ready' AND COALESCE(render_kind, 'export') = 'export'
      AND superseded_at IS NULL AND file_deleted_at IS NULL AND project_id IS NOT NULL;

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS stitch_jobs_retention_idx;
DROP INDEX CONCURRENTLY IF EXISTS ytdlp_logs_job_cursor_idx;
DROP INDEX CONCURRENTLY IF EXISTS channels_normalized_url_idx;
