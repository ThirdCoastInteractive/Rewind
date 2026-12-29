-- +goose Up
ALTER TABLE videos
    ADD COLUMN deleted_at timestamptz,
    ADD COLUMN purge_after timestamptz;

ALTER TABLE channels
    ADD COLUMN deleted_at timestamptz,
    ADD COLUMN purge_after timestamptz;

CREATE INDEX videos_purge_after_idx ON videos (purge_after) WHERE deleted_at IS NOT NULL;
CREATE INDEX channels_purge_after_idx ON channels (purge_after) WHERE deleted_at IS NOT NULL;

CREATE TABLE storage_deletions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    target_kind text NOT NULL CHECK (target_kind IN ('video', 'channel')),
    target_id uuid NOT NULL,
    actor text NOT NULL,
    dry_run boolean NOT NULL,
    force boolean NOT NULL,
    bytes_freed bigint NOT NULL DEFAULT 0,
    files jsonb NOT NULL DEFAULT '[]',
    blockers jsonb NOT NULL DEFAULT '[]',
    status text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    purged_at timestamptz
);

-- +goose Down
DROP TABLE IF EXISTS storage_deletions;
DROP INDEX IF EXISTS channels_purge_after_idx;
DROP INDEX IF EXISTS videos_purge_after_idx;
ALTER TABLE channels DROP COLUMN IF EXISTS purge_after, DROP COLUMN IF EXISTS deleted_at;
ALTER TABLE videos DROP COLUMN IF EXISTS purge_after, DROP COLUMN IF EXISTS deleted_at;
