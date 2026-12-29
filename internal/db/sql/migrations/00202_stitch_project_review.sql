-- +goose Up
-- Agents mark a project ready for a person to review. A person marks it ready
-- to upload. The review gallery hides a project once a YouTube upload succeeds
-- or a YouTube video id is stored.
ALTER TABLE stitch_projects
    ADD COLUMN review_status text NOT NULL DEFAULT '',
    ADD COLUMN review_marked_at timestamptz,
    ADD COLUMN review_marked_by uuid REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN upload_ready_at timestamptz,
    ADD COLUMN upload_ready_by uuid REFERENCES users(id) ON DELETE SET NULL,
    ADD CONSTRAINT stitch_projects_review_status_check
        CHECK (review_status IN ('', 'review', 'upload'));

CREATE INDEX idx_stitch_projects_review_gallery
    ON stitch_projects (review_marked_at DESC NULLS LAST, id)
    WHERE archived_at IS NULL AND review_status IN ('review', 'upload');

-- +goose Down
DROP INDEX IF EXISTS idx_stitch_projects_review_gallery;
ALTER TABLE stitch_projects
    DROP CONSTRAINT IF EXISTS stitch_projects_review_status_check,
    DROP COLUMN IF EXISTS upload_ready_by,
    DROP COLUMN IF EXISTS upload_ready_at,
    DROP COLUMN IF EXISTS review_marked_by,
    DROP COLUMN IF EXISTS review_marked_at,
    DROP COLUMN IF EXISTS review_status;
