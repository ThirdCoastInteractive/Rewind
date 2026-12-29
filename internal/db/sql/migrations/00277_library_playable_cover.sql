-- +goose NO TRANSACTION
-- +goose Up
-- The unfiltered ranked grid needs only the tenant, ID and timestamp
-- before pagination. Avoid probing large metadata rows for each match.
CREATE INDEX CONCURRENTLY IF NOT EXISTS videos_library_match_idx
    ON videos (tenant_id,id) INCLUDE (created_at)
    WHERE deleted_at IS NULL AND media <> 'metadata';

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS videos_library_match_idx;
