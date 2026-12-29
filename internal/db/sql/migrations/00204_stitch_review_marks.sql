-- +goose Up
-- Markers and sections stay on the project so an agent can find the moment.
-- Later review marks do not clear them.
ALTER TABLE stitch_projects
    ADD COLUMN review_marks jsonb NOT NULL DEFAULT '[]'::jsonb;

-- +goose Down
ALTER TABLE stitch_projects
    DROP COLUMN IF EXISTS review_marks;
