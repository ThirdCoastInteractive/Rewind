-- +goose Up
-- Ready-for-upload applies to one project revision. A later revision is
-- working again: it is not approved and it is not in the review queue.
ALTER TABLE stitch_projects
    ADD COLUMN upload_ready_revision bigint;

UPDATE stitch_projects
SET upload_ready_revision = revision
WHERE review_status = 'upload'
  AND upload_ready_revision IS NULL;

-- +goose Down
ALTER TABLE stitch_projects
    DROP COLUMN IF EXISTS upload_ready_revision;
