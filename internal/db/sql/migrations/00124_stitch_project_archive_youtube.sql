-- +goose Up
ALTER TABLE stitch_projects
    ADD COLUMN archived_at TIMESTAMPTZ,
    ADD COLUMN youtube_chapters JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN youtube_playlist TEXT NOT NULL DEFAULT '';
-- +goose Down
ALTER TABLE stitch_projects
    DROP COLUMN IF EXISTS youtube_playlist,
    DROP COLUMN IF EXISTS youtube_chapters,
    DROP COLUMN IF EXISTS archived_at;
