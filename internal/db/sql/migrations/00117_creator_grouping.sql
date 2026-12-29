-- +goose Up
ALTER TABLE creators ADD COLUMN archived_at TIMESTAMPTZ NULL;
CREATE INDEX creators_active_name_idx ON creators (lower(name)) WHERE archived_at IS NULL;

CREATE TABLE creator_grouping_reset_snapshots (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    operation_key TEXT NOT NULL UNIQUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    channels JSONB NOT NULL,
    creators JSONB NOT NULL,
    suggestions JSONB NOT NULL,
    channel_count BIGINT NOT NULL,
    creator_count BIGINT NOT NULL,
    suggestion_count BIGINT NOT NULL
);

-- +goose Down
DROP TABLE IF EXISTS creator_grouping_reset_snapshots;
DROP INDEX IF EXISTS creators_active_name_idx;
ALTER TABLE creators DROP COLUMN IF EXISTS archived_at;
