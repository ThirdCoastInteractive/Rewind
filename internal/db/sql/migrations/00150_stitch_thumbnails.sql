-- +goose Up
CREATE TABLE thumb_styles (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id uuid NOT NULL,
    key text NOT NULL,
    show_id uuid,
    person_id uuid,
    inherits text,
    body jsonb NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, key)
);

CREATE TABLE stitch_thumbnails (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id uuid NOT NULL REFERENCES stitch_projects(id) ON DELETE CASCADE,
    name text NOT NULL DEFAULT '',
    size_preset text NOT NULL CHECK (size_preset IN ('yt','long','short')),
    spec jsonb NOT NULL,
    rev integer NOT NULL DEFAULT 1,
    status text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','rendered','error')),
    asset_id uuid REFERENCES stitch_assets(id) ON DELETE SET NULL,
    width integer,
    height integer,
    bytes integer,
    error text,
    author_kind text NOT NULL CHECK (author_kind IN ('human','bot')),
    author_id uuid NOT NULL,
    author_name text NOT NULL DEFAULT '',
    last_editor_kind text NOT NULL CHECK (last_editor_kind IN ('human','bot')),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX stitch_thumbnails_project_updated ON stitch_thumbnails(project_id, updated_at DESC);

-- Every immutable render remains associated with its thumbnail even after a
-- later edit clears the current asset_id on stitch_thumbnails.
CREATE TABLE stitch_thumbnail_renders (
    id bigserial PRIMARY KEY,
    thumbnail_id uuid NOT NULL REFERENCES stitch_thumbnails(id) ON DELETE CASCADE,
    rev integer NOT NULL,
    asset_id uuid NOT NULL REFERENCES stitch_assets(id) ON DELETE RESTRICT,
    created_at timestamptz NOT NULL DEFAULT now(),
    quality integer NOT NULL,
    width integer NOT NULL,
    height integer NOT NULL,
    bytes integer NOT NULL
);
CREATE INDEX stitch_thumbnail_renders_recent ON stitch_thumbnail_renders(thumbnail_id,created_at DESC,id DESC);

ALTER TABLE stitch_projects ADD COLUMN thumbnail_id uuid REFERENCES stitch_thumbnails(id) ON DELETE SET NULL;

CREATE TABLE thumb_history (
    id bigserial PRIMARY KEY,
    thumbnail_id uuid NOT NULL REFERENCES stitch_thumbnails(id) ON DELETE CASCADE,
    rev integer NOT NULL,
    at timestamptz NOT NULL DEFAULT now(),
    author_kind text NOT NULL CHECK (author_kind IN ('human','bot')),
    author_id uuid NOT NULL,
    author_name text NOT NULL DEFAULT '',
    action text NOT NULL,
    summary text NOT NULL DEFAULT '',
    spec_before jsonb NOT NULL,
    spec_after jsonb NOT NULL,
    project_thumbnail_before uuid,
    project_thumbnail_after uuid,
    undo_of_rev integer,
    redo_of_rev integer
);
CREATE INDEX thumb_history_thumbnail_rev ON thumb_history(thumbnail_id, rev DESC);

CREATE TABLE retry_requests (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    kind text NOT NULL CHECK (kind IN ('thumbnail','overlay')),
    target_id uuid NOT NULL,
    project_id uuid NOT NULL,
    note text NOT NULL DEFAULT '',
    requested_by uuid NOT NULL,
    requested_at timestamptz NOT NULL DEFAULT now(),
    target_author_kind text,
    target_author_id uuid,
    status text NOT NULL DEFAULT 'open' CHECK (status IN ('open','resolved')),
    resolution text CHECK (resolution IN ('redone','declined')),
    new_target_id uuid,
    resolved_by uuid,
    resolved_at timestamptz,
    comment text NOT NULL DEFAULT ''
);
CREATE INDEX retry_requests_project_status ON retry_requests(project_id, status, requested_at DESC);

-- +goose Down
DROP TABLE IF EXISTS retry_requests;
DROP TABLE IF EXISTS thumb_history;
DROP TABLE IF EXISTS stitch_thumbnail_renders;
ALTER TABLE stitch_projects DROP COLUMN IF EXISTS thumbnail_id;
DROP TABLE IF EXISTS stitch_thumbnails;
DROP TABLE IF EXISTS thumb_styles;
