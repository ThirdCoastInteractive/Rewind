-- +goose Up
-- 00217 drops a review project by archiving it and setting review_status to
-- dropped in one update. 00233 blocks every archive of a project that is in
-- review, including that drop. Storage cleanup still cannot archive a project
-- that stays in review.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION storage_guard_review_archive() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.archived_at IS NULL AND NEW.archived_at IS NOT NULL
       AND NEW.review_status IS DISTINCT FROM 'dropped'
       AND (OLD.review_status = 'review' OR NEW.review_status = 'review') THEN
        RAISE EXCEPTION 'Project is in review. Return it to working before archiving.' USING ERRCODE='check_violation', CONSTRAINT='stitch_review_locked';
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION storage_guard_review_archive() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.archived_at IS NULL AND NEW.archived_at IS NOT NULL
       AND (OLD.review_status = 'review' OR NEW.review_status = 'review') THEN
        RAISE EXCEPTION 'Project is in review. Return it to working before archiving.' USING ERRCODE='check_violation', CONSTRAINT='stitch_review_locked';
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd
