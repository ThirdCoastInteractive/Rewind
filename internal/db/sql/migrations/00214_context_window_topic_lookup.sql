-- +goose NO TRANSACTION

-- +goose Up
-- The topic primary key starts with tenant_id. Cascading deletion from
-- context_windows only supplies window_id.
CREATE INDEX CONCURRENTLY IF NOT EXISTS context_window_topics_window_lookup_idx
    ON context_window_topics (window_id);

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS context_window_topics_window_lookup_idx;
