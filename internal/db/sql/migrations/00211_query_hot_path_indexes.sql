-- +goose NO TRANSACTION

-- +goose Up
CREATE INDEX CONCURRENTLY IF NOT EXISTS download_jobs_video_lookup_idx
    ON download_jobs (video_id) WHERE video_id IS NOT NULL;
-- Compare the original URL as well as the digest in each lookup.
CREATE INDEX CONCURRENTLY IF NOT EXISTS download_jobs_exact_url_digest_idx
    ON download_jobs (md5(url));
CREATE INDEX CONCURRENTLY IF NOT EXISTS ingest_jobs_video_lookup_idx
    ON ingest_jobs (video_id) WHERE video_id IS NOT NULL;
CREATE INDEX CONCURRENTLY IF NOT EXISTS clips_video_lookup_idx ON clips (video_id, created_at DESC);
CREATE INDEX CONCURRENTLY IF NOT EXISTS osint_flags_video_lookup_idx
    ON osint_flags (video_id) WHERE video_id IS NOT NULL;
CREATE INDEX CONCURRENTLY IF NOT EXISTS domain_events_video_lookup_idx
    ON domain_events (video_id) WHERE video_id IS NOT NULL;
CREATE INDEX CONCURRENTLY IF NOT EXISTS commenter_edges_video_lookup_idx
    ON commenter_edges (video_id) WHERE video_id IS NOT NULL;
CREATE INDEX CONCURRENTLY IF NOT EXISTS channel_edges_video_lookup_idx
    ON channel_edges (video_id) WHERE video_id IS NOT NULL;
CREATE INDEX CONCURRENTLY IF NOT EXISTS user_videos_video_lookup_idx ON user_videos (video_id);
CREATE INDEX CONCURRENTLY IF NOT EXISTS people_representative_lookup_idx
    ON people (representative_id) WHERE representative_id IS NOT NULL;

CREATE INDEX CONCURRENTLY IF NOT EXISTS videos_finished_kick_candidates_idx
    ON videos (tenant_id)
    WHERE deleted_at IS NULL AND media = 'file' AND NOT ingest_open
      AND duration_seconds > 0 AND video_path IS NOT NULL AND video_path <> ''
      AND (
          src ILIKE '%kick.com/%'
          OR COALESCE(info->>'extractor', '') ILIKE 'kick%'
          OR COALESCE(info->>'extractor_key', '') ILIKE 'kick%'
      );

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS videos_finished_kick_candidates_idx;
DROP INDEX CONCURRENTLY IF EXISTS people_representative_lookup_idx;
DROP INDEX CONCURRENTLY IF EXISTS user_videos_video_lookup_idx;
DROP INDEX CONCURRENTLY IF EXISTS channel_edges_video_lookup_idx;
DROP INDEX CONCURRENTLY IF EXISTS commenter_edges_video_lookup_idx;
DROP INDEX CONCURRENTLY IF EXISTS domain_events_video_lookup_idx;
DROP INDEX CONCURRENTLY IF EXISTS osint_flags_video_lookup_idx;
DROP INDEX CONCURRENTLY IF EXISTS clips_video_lookup_idx;
DROP INDEX CONCURRENTLY IF EXISTS ingest_jobs_video_lookup_idx;
DROP INDEX CONCURRENTLY IF EXISTS download_jobs_exact_url_digest_idx;
DROP INDEX CONCURRENTLY IF EXISTS download_jobs_video_lookup_idx;
