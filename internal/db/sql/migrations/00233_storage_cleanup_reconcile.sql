-- +goose Up
-- Some installations applied 00227 before its retry and deletion guards
-- were added. Reconcile them without changing or removing existing jobs.
ALTER TABLE storage_cleanup_items ADD COLUMN IF NOT EXISTS next_attempt_at timestamptz NOT NULL DEFAULT now();

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION storage_guard_scheduled_video_delete() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.deleted_at IS NOT NULL AND current_setting('rewind.cleanup_worker',true) IS DISTINCT FROM 'on' THEN
        RAISE EXCEPTION 'Scheduled cleanup must finish through the storage worker' USING ERRCODE='check_violation', CONSTRAINT='storage_video_purge_claimed';
    END IF;
    RETURN OLD;
END $$;
-- +goose StatementEnd
DROP TRIGGER IF EXISTS storage_guard_scheduled_video_delete ON videos;
CREATE TRIGGER storage_guard_scheduled_video_delete BEFORE DELETE ON videos
FOR EACH ROW EXECUTE FUNCTION storage_guard_scheduled_video_delete();

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION storage_guard_media_release() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF ((OLD.video_path IS NOT NULL AND NEW.video_path IS NULL) OR (OLD.media='file' AND NEW.media='metadata')) AND (
        EXISTS(SELECT 1 FROM storage_project_video_refs WHERE video_id=OLD.id)
        OR EXISTS(SELECT 1 FROM storage_render_video_refs WHERE video_id=OLD.id)
        OR EXISTS(SELECT 1 FROM clips WHERE video_id=OLD.id AND archived_at IS NULL)
        OR EXISTS(SELECT 1 FROM clip_exports ce JOIN clips cl ON cl.id=ce.clip_id WHERE cl.video_id=OLD.id AND ce.status::text IN ('queued','processing'))
        OR EXISTS(SELECT 1 FROM compose_jobs WHERE video_id=OLD.id AND status::text IN ('queued','processing'))
        OR EXISTS(SELECT 1 FROM voice_campaign_targets WHERE video_id=OLD.id)
        OR EXISTS(SELECT 1 FROM download_jobs WHERE video_id=OLD.id AND status::text IN ('queued','processing'))
        OR EXISTS(SELECT 1 FROM ingest_jobs WHERE video_id=OLD.id AND status::text IN ('queued','processing'))
        OR EXISTS(SELECT 1 FROM ml_jobs WHERE video_id=OLD.id AND status::text IN ('queued','processing','waiting_model','waiting_assets','retry_wait','paused'))
    ) THEN
        RAISE EXCEPTION 'Video is referenced by a project or active render' USING ERRCODE='check_violation', CONSTRAINT='storage_source_in_use';
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd
DROP TRIGGER IF EXISTS storage_guard_media_release ON videos;
CREATE TRIGGER storage_guard_media_release BEFORE UPDATE OF video_path,media ON videos
FOR EACH ROW EXECUTE FUNCTION storage_guard_media_release();

-- Archiving removes a project's source references. A queued review must
-- first be returned from review; already-archived projects can still be restored.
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
DROP TRIGGER IF EXISTS storage_guard_review_archive ON stitch_projects;
CREATE TRIGGER storage_guard_review_archive BEFORE UPDATE OF archived_at ON stitch_projects
FOR EACH ROW EXECUTE FUNCTION storage_guard_review_archive();

-- +goose Down
DROP TRIGGER IF EXISTS storage_guard_review_archive ON stitch_projects;
DROP FUNCTION IF EXISTS storage_guard_review_archive();
-- The reconciled objects may already have been present in 00227. Retaining
-- them avoids weakening safety or dropping retry data on rollback.
