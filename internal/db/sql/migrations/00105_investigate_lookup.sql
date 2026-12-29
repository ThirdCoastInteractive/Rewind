-- +goose NO TRANSACTION

-- +goose Up

CREATE INDEX CONCURRENTLY IF NOT EXISTS commenters_author_id_idx
    ON commenters (author_id);

CREATE INDEX CONCURRENTLY IF NOT EXISTS commenters_author_url_idx
    ON commenters (author_url)
    WHERE author_url <> '';

CREATE INDEX CONCURRENTLY IF NOT EXISTS osint_flags_open_created_idx
    ON osint_flags (created_at DESC)
    WHERE dismissed_at IS NULL;

-- +goose Down

DROP INDEX CONCURRENTLY IF EXISTS osint_flags_open_created_idx;
DROP INDEX CONCURRENTLY IF EXISTS commenters_author_url_idx;
DROP INDEX CONCURRENTLY IF EXISTS commenters_author_id_idx;
