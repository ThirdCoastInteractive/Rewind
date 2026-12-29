-- +goose NO TRANSACTION
-- +goose Up
-- Keep uncommon oversized labels valid even when they exceed a btree tuple.
CREATE INDEX CONCURRENTLY IF NOT EXISTS topic_tags_summary_idx
    ON topic_tags(tenant_id, moment_count, channel_count) INCLUDE (slug, title, last_moment_at)
    WHERE octet_length(slug) + octet_length(title) <= 2000;
CREATE INDEX CONCURRENTLY IF NOT EXISTS topic_tags_long_idx
    ON topic_tags(tenant_id) WHERE octet_length(slug) + octet_length(title) > 2000;

CREATE OR REPLACE VIEW topic_tag_summary AS
    SELECT tenant_id, slug, title, moment_count, channel_count, last_moment_at
    FROM topic_tags WHERE octet_length(slug) + octet_length(title) <= 2000
    UNION ALL
    SELECT tenant_id, slug, title, moment_count, channel_count, last_moment_at
    FROM topic_tags WHERE octet_length(slug) + octet_length(title) > 2000;

CREATE INDEX CONCURRENTLY IF NOT EXISTS context_windows_live_video_idx
    ON context_windows(video_id, id) INCLUDE (updated_at) WHERE NOT stale AND kind = 'window';
CREATE INDEX CONCURRENTLY IF NOT EXISTS videos_channel_video_idx
    ON videos(channel_row_id, id);
CREATE INDEX CONCURRENTLY IF NOT EXISTS face_directory_person_set_idx
    ON face_observations(person_id, set_id)
    WHERE person_id IS NOT NULL AND eligible AND NOT dismissed;

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS face_directory_person_set_idx;
DROP INDEX CONCURRENTLY IF EXISTS videos_channel_video_idx;
DROP INDEX CONCURRENTLY IF EXISTS context_windows_live_video_idx;
DROP VIEW IF EXISTS topic_tag_summary;
DROP INDEX CONCURRENTLY IF EXISTS topic_tags_long_idx;
DROP INDEX CONCURRENTLY IF EXISTS topic_tags_summary_idx;
