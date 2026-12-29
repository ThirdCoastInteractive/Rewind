-- +goose NO TRANSACTION

-- +goose Up

-- The Network page ranks sparse commenter IDs before loading wide commenter rows.
-- Keep those rank keys available from the ID index to avoid random heap reads.
CREATE INDEX CONCURRENTLY IF NOT EXISTS commenters_network_rank_cover_idx
    ON commenters (id)
    INCLUDE (comment_count);

-- +goose Down

DROP INDEX CONCURRENTLY IF EXISTS commenters_network_rank_cover_idx;
