-- +goose NO TRANSACTION

-- +goose Up

-- Count-order index for finding the sparse node cutoff. Keep display_name out:
-- it can be arbitrarily large and is only needed to break cutoff ties.
CREATE INDEX CONCURRENTLY IF NOT EXISTS commenters_network_count_rank_idx
    ON commenters (comment_count DESC)
    INCLUDE (id);

CREATE INDEX CONCURRENTLY IF NOT EXISTS commenters_network_channel_count_rank_idx
    ON commenters (comment_count DESC)
    INCLUDE (id)
    WHERE channel_id IS NOT NULL;

-- +goose Down

DROP INDEX CONCURRENTLY IF EXISTS commenters_network_channel_count_rank_idx;
DROP INDEX CONCURRENTLY IF EXISTS commenters_network_count_rank_idx;
