-- +goose Up
-- A person can drop a project from review. dropped means do not fix it.
-- The review action also sets archived_at, which removes it from the queue.
ALTER TABLE stitch_projects DROP CONSTRAINT stitch_projects_review_status_check;
ALTER TABLE stitch_projects
    ADD CONSTRAINT stitch_projects_review_status_check
        CHECK (review_status IN ('', 'review', 'upload', 'dropped'));

-- +goose Down
UPDATE stitch_projects SET review_status = '' WHERE review_status = 'dropped';
ALTER TABLE stitch_projects DROP CONSTRAINT stitch_projects_review_status_check;
ALTER TABLE stitch_projects
    ADD CONSTRAINT stitch_projects_review_status_check
        CHECK (review_status IN ('', 'review', 'upload'));
