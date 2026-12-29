-- +goose Up
-- Full thumbnail compositions, show themes, and a per-channel usage log.
-- Legacy thumb_styles stay text-only presets. Pixel specs stay in stitch_thumbnails.

CREATE TABLE thumbnail_templates (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    key text NOT NULL UNIQUE,
    name text NOT NULL,
    description text NOT NULL DEFAULT '',
    tags text[] NOT NULL DEFAULT '{}',
    spec jsonb NOT NULL,
    preview_path text NOT NULL DEFAULT '',
    version integer NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT thumbnail_templates_key_check CHECK (key ~ '^[a-z0-9][a-z0-9_-]{0,63}$')
);

CREATE TABLE show_themes (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    key text NOT NULL UNIQUE,
    name text NOT NULL,
    show_creator_id uuid REFERENCES creators(id) ON DELETE SET NULL,
    channel_id uuid REFERENCES channels(id) ON DELETE SET NULL,
    body jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT show_themes_key_check CHECK (key ~ '^[a-z0-9][a-z0-9._-]{0,63}$')
);
CREATE INDEX show_themes_creator_idx ON show_themes (show_creator_id) WHERE show_creator_id IS NOT NULL;
CREATE INDEX show_themes_channel_idx ON show_themes (channel_id) WHERE channel_id IS NOT NULL;

CREATE TABLE thumbnail_template_usage (
    id bigserial PRIMARY KEY,
    channel_id uuid REFERENCES channels(id) ON DELETE CASCADE,
    template_key text NOT NULL,
    project_id uuid REFERENCES stitch_projects(id) ON DELETE SET NULL,
    video_id uuid REFERENCES videos(id) ON DELETE SET NULL,
    aspect text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX thumbnail_template_usage_channel_recent_idx
    ON thumbnail_template_usage (channel_id, created_at DESC, id DESC);

CREATE TABLE thumbnail_assets (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    kind text NOT NULL CHECK (kind IN ('sticker', 'arrow', 'burst', 'texture', 'logo')),
    pack text NOT NULL DEFAULT '',
    key text NOT NULL,
    path text NOT NULL,
    mime text NOT NULL DEFAULT '',
    owner_id uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (kind, pack, key)
);

-- +goose Down
DROP TABLE IF EXISTS thumbnail_assets;
DROP TABLE IF EXISTS thumbnail_template_usage;
DROP TABLE IF EXISTS show_themes;
DROP TABLE IF EXISTS thumbnail_templates;
