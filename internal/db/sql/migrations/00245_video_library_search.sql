-- +goose NO TRANSACTION
-- +goose Up
-- Keep broad library queries out of the much larger metadata-only catalog.
CREATE INDEX CONCURRENTLY IF NOT EXISTS videos_playable_library_search_gin
    ON videos USING GIN (video_search_vector(title, NULL::text, NULL::text[], description))
    WHERE deleted_at IS NULL AND media <> 'metadata';

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS videos_playable_library_search_gin;
