-- +goose Up
CREATE TABLE discards (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    item_type TEXT NOT NULL CHECK (item_type IN ('clip','segment','moment','layout','project')),
    item_identity TEXT NOT NULL DEFAULT '',
    source_video_id UUID NOT NULL REFERENCES videos(id),
    start_us BIGINT NOT NULL DEFAULT 0,
    end_us BIGINT NOT NULL DEFAULT 0,
    layout_identity TEXT NOT NULL DEFAULT '',
    reason TEXT NOT NULL CHECK (length(btrim(reason)) > 0),
    owner_id TEXT NOT NULL,
    author_id TEXT NOT NULL,
    author_name TEXT NOT NULL,
    author_kind TEXT NOT NULL CHECK (author_kind IN ('human','bot')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    restored_at TIMESTAMPTZ,
    restored_by TEXT,
    CHECK (start_us >= 0),
    CHECK (end_us >= start_us),
    CHECK (item_type = 'layout' OR end_us > start_us),
    CHECK (item_type <> 'layout' OR layout_identity ~ '^[0-9a-f]{64}$')
);

CREATE INDEX discards_source_active_idx ON discards(owner_id, source_video_id, created_at DESC) WHERE restored_at IS NULL;
CREATE INDEX discards_source_range_active_idx ON discards(owner_id, source_video_id, start_us, end_us) WHERE restored_at IS NULL;

-- +goose Down
DROP TABLE IF EXISTS discards;
