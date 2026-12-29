-- +goose Up
-- Shared plate and clipart library. A version row is immutable.
-- Editing an asset inserts a new version and moves head_version_id.
-- Layers store the version id, so a later edit does not change them.
CREATE TABLE library_assets (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    kind text NOT NULL CHECK (kind IN ('plate', 'clipart')),
    title text NOT NULL DEFAULT '',
    tags text[] NOT NULL DEFAULT '{}',
    collection text NOT NULL DEFAULT '',
    show_key text NOT NULL DEFAULT '',
    owner_id uuid,
    favorite boolean NOT NULL DEFAULT false,
    archived_at timestamptz,
    head_version_id uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE library_asset_versions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    asset_id uuid NOT NULL REFERENCES library_assets(id),
    version integer NOT NULL,
    path text NOT NULL,
    mime text NOT NULL,
    width integer NOT NULL,
    height integer NOT NULL,
    bytes bigint NOT NULL,
    sha256 text NOT NULL,
    has_alpha boolean NOT NULL DEFAULT false,
    source text NOT NULL CHECK (source IN ('generate', 'import', 'upload')),
    model_id text NOT NULL DEFAULT '',
    prompt text NOT NULL DEFAULT '',
    negative text NOT NULL DEFAULT '',
    seed bigint,
    settings jsonb NOT NULL DEFAULT '{}'::jsonb,
    original_version_id uuid,
    license text NOT NULL DEFAULT '',
    created_by uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (asset_id, version),
    UNIQUE (sha256)
);

ALTER TABLE library_assets
    ADD CONSTRAINT library_assets_head_version_fk
    FOREIGN KEY (head_version_id) REFERENCES library_asset_versions(id);

CREATE INDEX library_assets_owner_idx ON library_assets (owner_id) WHERE archived_at IS NULL;
CREATE INDEX library_assets_kind_idx ON library_assets (kind, updated_at DESC);

-- Byte sessions for library ingest. The request schema has no filesystem path.
CREATE TABLE library_uploads (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id uuid,
    expires_at timestamptz NOT NULL,
    size bigint NOT NULL DEFAULT 0,
    mime text NOT NULL DEFAULT '',
    sha256 text NOT NULL DEFAULT '',
    state text NOT NULL CHECK (state IN ('open', 'complete', 'expired')),
    path text NOT NULL DEFAULT '',
    version_id uuid,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX library_uploads_open_idx ON library_uploads (expires_at) WHERE state = 'open';

-- image_gen is a plate or clipart job. video_id stays required for every other kind.
ALTER TABLE ml_jobs DROP CONSTRAINT IF EXISTS ml_jobs_kind_check;
ALTER TABLE ml_jobs ADD CONSTRAINT ml_jobs_kind_check CHECK (
    kind IN ('transcribe','refine_boundaries','context_windows','visual_index','face_index',
             'comment_classify','speech_tone','diarize','audio_events','clip_judgment','voice_match',
             'align_words','image_gen')
);

ALTER TABLE ml_jobs ALTER COLUMN video_id DROP NOT NULL;
ALTER TABLE ml_jobs DROP CONSTRAINT IF EXISTS ml_jobs_video_id_image_gen;
ALTER TABLE ml_jobs ADD CONSTRAINT ml_jobs_video_id_image_gen CHECK (
    video_id IS NOT NULL OR kind = 'image_gen'
);

-- NULL video_id values are distinct in ml_jobs_input_identity_key.
-- This partial index is what makes a repeated plate prompt return the same row.
CREATE UNIQUE INDEX ml_jobs_image_gen_identity
    ON ml_jobs (kind, model_digest, prompt_version, input_hash)
    WHERE video_id IS NULL AND kind = 'image_gen';

-- library.max_bytes is an admin runtime_settings value. This migration does not
-- invent a number. Uploads fail until an operator sets that key.

-- +goose Down
-- Put the selected cover back on the rendered row when the pin still belongs to it.
UPDATE stitch_thumbnails AS t
SET asset_id = pin.asset_id
FROM (
    SELECT p.thumbnail_id,
           (p.variants #>> '{A,thumbnail_asset_id}')::uuid AS asset_id
    FROM stitch_projects AS p
    WHERE p.thumbnail_id IS NOT NULL
      AND COALESCE(p.variants #>> '{A,thumbnail_asset_id}', '') <> ''
) AS pin
WHERE t.id = pin.thumbnail_id
  AND t.status = 'rendered'
  AND EXISTS (
      SELECT 1 FROM stitch_thumbnail_renders AS r
      WHERE r.thumbnail_id = t.id AND r.asset_id = pin.asset_id
  );

DROP INDEX IF EXISTS ml_jobs_image_gen_identity;
DELETE FROM ml_jobs WHERE kind = 'image_gen';
ALTER TABLE ml_jobs DROP CONSTRAINT IF EXISTS ml_jobs_video_id_image_gen;
ALTER TABLE ml_jobs ALTER COLUMN video_id SET NOT NULL;
ALTER TABLE ml_jobs DROP CONSTRAINT IF EXISTS ml_jobs_kind_check;
ALTER TABLE ml_jobs ADD CONSTRAINT ml_jobs_kind_check CHECK (
    kind IN ('transcribe','refine_boundaries','context_windows','visual_index','face_index',
             'comment_classify','speech_tone','diarize','audio_events','clip_judgment','voice_match',
             'align_words')
);

ALTER TABLE library_assets DROP CONSTRAINT IF EXISTS library_assets_head_version_fk;
DROP TABLE IF EXISTS library_uploads;
DROP TABLE IF EXISTS library_asset_versions;
DROP TABLE IF EXISTS library_assets;
