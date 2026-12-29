-- +goose Up
-- Nullable parent link and YouTube video id. Not backfilled.
ALTER TABLE stitch_projects
    ADD COLUMN parent_project_id UUID NULL REFERENCES stitch_projects(id) ON DELETE SET NULL,
    ADD COLUMN youtube_video_id TEXT NULL;

CREATE INDEX idx_stitch_projects_parent_project_id ON stitch_projects (parent_project_id);

-- +goose Down
DROP INDEX IF EXISTS idx_stitch_projects_parent_project_id;
ALTER TABLE stitch_projects
    DROP COLUMN IF EXISTS youtube_video_id,
    DROP COLUMN IF EXISTS parent_project_id;
