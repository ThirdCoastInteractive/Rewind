-- +goose Up
-- A note stays on the project when someone sends it back from review.
-- Later review marks do not clear it.
ALTER TABLE stitch_projects
    ADD COLUMN review_note text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE stitch_projects
    DROP COLUMN IF EXISTS review_note;
