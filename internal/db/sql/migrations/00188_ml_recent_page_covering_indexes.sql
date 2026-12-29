-- +goose NO TRANSACTION

-- +goose Up

-- ListRecentMLJobs ranks every non-cancelled job before loading its wide row.
-- Keep the ranking inputs and video duration available from narrow indexes so
-- that this pass can avoid reading the job and video heaps.
CREATE INDEX CONCURRENTLY IF NOT EXISTS ml_jobs_recent_page_idx
    ON ml_jobs (status, priority, updated_at DESC, created_at, id, video_id)
    WHERE status <> 'cancelled';

CREATE INDEX CONCURRENTLY IF NOT EXISTS videos_duration_page_cover_idx
    ON videos (id) INCLUDE (duration_seconds);

-- Dependency checks compare prior/replacement succeeded jobs for each video.
-- Keep those history lookups index-only, including the updated_at cutoff used
-- when checking whether a later successful job replaced a failed one.
CREATE INDEX CONCURRENTLY IF NOT EXISTS ml_jobs_succeeded_dependency_idx
    ON ml_jobs (video_id, kind, updated_at)
    WHERE status = 'succeeded';

-- +goose Down

DROP INDEX CONCURRENTLY IF EXISTS videos_duration_page_cover_idx;
DROP INDEX CONCURRENTLY IF EXISTS ml_jobs_succeeded_dependency_idx;
DROP INDEX CONCURRENTLY IF EXISTS ml_jobs_recent_page_idx;
