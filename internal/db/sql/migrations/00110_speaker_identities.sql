-- +goose Up
CREATE TABLE video_speaker_identities (
    video_id UUID NOT NULL REFERENCES videos(id) ON DELETE CASCADE,
    source_fingerprint TEXT NOT NULL CHECK (source_fingerprint <> ''),
    turn_hash TEXT NOT NULL CHECK (turn_hash <> ''),
    speaker TEXT NOT NULL CHECK (speaker <> ''),
    display_name TEXT NOT NULL DEFAULT '',
    creator_id UUID REFERENCES creators(id) ON DELETE SET NULL,
    wiki_tenant_id UUID,
    wiki_tree TEXT,
    wiki_slug TEXT,
    actor_id UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (video_id, source_fingerprint, turn_hash, speaker),
    CHECK ((wiki_tenant_id IS NULL AND wiki_tree IS NULL AND wiki_slug IS NULL)
        OR (wiki_tenant_id IS NOT NULL AND wiki_tree IS NOT NULL AND wiki_slug IS NOT NULL)),
    FOREIGN KEY (wiki_tenant_id, wiki_tree, wiki_slug)
        REFERENCES wiki_pages(tenant_id, tree, slug) ON DELETE SET NULL
);

CREATE INDEX video_speaker_identities_creator_idx
    ON video_speaker_identities (creator_id) WHERE creator_id IS NOT NULL;

-- +goose Down
DROP TABLE IF EXISTS video_speaker_identities;
