-- +goose Up
-- Title and thumbnail alternates for a stitch project. A is the live default
-- and is mirrored onto title and thumbnail_id by the application.
ALTER TABLE stitch_projects
    ADD COLUMN variants JSONB NOT NULL DEFAULT '{}'::jsonb;

-- +goose Down
ALTER TABLE stitch_projects
    DROP COLUMN IF EXISTS variants;
