-- +goose NO TRANSACTION
-- +goose Up
CREATE INDEX CONCURRENTLY IF NOT EXISTS videos_open_capture_updated_idx
    ON videos(updated_at) WHERE ingest_open;
CREATE INDEX CONCURRENTLY IF NOT EXISTS youtube_uploads_active_project_idx
    ON youtube_uploads(project_id) WHERE status IN ('uploading','unknown','uploaded');
CREATE INDEX CONCURRENTLY IF NOT EXISTS ml_jobs_caption_latest_idx
    ON ml_jobs(video_id,
        (status IN ('queued','processing','retry_wait','waiting_assets','waiting_model','paused')) DESC,
        (status='superseded'), updated_at DESC, id)
    WHERE kind='transcribe' AND range_start IS NULL AND range_end IS NULL AND NOT repair_transcript;

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS ml_jobs_caption_latest_idx;
DROP INDEX CONCURRENTLY IF EXISTS youtube_uploads_active_project_idx;
DROP INDEX CONCURRENTLY IF EXISTS videos_open_capture_updated_idx;
