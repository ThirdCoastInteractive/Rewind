-- +goose NO TRANSACTION

-- +goose Up
-- The retry sweep starts from these two bounded candidate sets before
-- checking transcript JSON and event state.
CREATE INDEX CONCURRENTLY IF NOT EXISTS videos_episode_ready_eligible_idx
    ON videos (id)
    WHERE episode_ready_eligible_at IS NOT NULL;

CREATE INDEX CONCURRENTLY IF NOT EXISTS download_jobs_episode_ready_candidates_idx
    ON download_jobs (finished_at, video_id)
    WHERE status = 'succeeded' AND finish_partial = FALSE AND video_id IS NOT NULL;

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS download_jobs_episode_ready_candidates_idx;
DROP INDEX CONCURRENTLY IF EXISTS videos_episode_ready_eligible_idx;
