-- +goose Up
-- Explicit deletes may remove a protected video. Filter deletes leave those
-- rows out before a deletion is written, so confirmed stays false for them.
ALTER TABLE storage_deletions ADD COLUMN confirmed boolean NOT NULL DEFAULT false;

-- The cleanup worker may finish a chosen-file delete. Source and thumbnail
-- paths stay when those files were not chosen. A full metadata release still
-- clears both paths and sets media to metadata.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION storage_guard_claimed_video() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.storage_purge_claimed_at IS NOT NULL AND
       ROW(NEW.protected,NEW.deleted_at,NEW.purge_after,NEW.channel_row_id,NEW.uploader,NEW.video_path,NEW.thumbnail_path,NEW.media,NEW.storage_purge_claimed_at)
       IS DISTINCT FROM
       ROW(OLD.protected,OLD.deleted_at,OLD.purge_after,OLD.channel_row_id,OLD.uploader,OLD.video_path,OLD.thumbnail_path,OLD.media,OLD.storage_purge_claimed_at)
       AND NOT (
           current_setting('rewind.cleanup_worker',true) IS NOT DISTINCT FROM 'on'
           AND NEW.storage_purge_claimed_at IS NULL
           AND NEW.deleted_at IS NULL AND NEW.purge_after IS NULL
           AND (NEW.video_path IS NOT DISTINCT FROM OLD.video_path OR NEW.video_path IS NULL)
           AND (NEW.thumbnail_path IS NOT DISTINCT FROM OLD.thumbnail_path OR NEW.thumbnail_path IS NULL)
           AND (NEW.media IS NOT DISTINCT FROM OLD.media OR (NEW.media = 'metadata' AND NEW.video_path IS NULL))
           AND (NEW.video_path IS NOT NULL OR NEW.media = 'metadata')
           AND NEW.protected IS NOT DISTINCT FROM OLD.protected
           AND NEW.channel_row_id IS NOT DISTINCT FROM OLD.channel_row_id
           AND NEW.uploader IS NOT DISTINCT FROM OLD.uploader
       ) THEN
        RAISE EXCEPTION 'Video cleanup has already started' USING ERRCODE='check_violation', CONSTRAINT='storage_video_purge_claimed';
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd

-- Live clips stay with the library row. They do not keep the source file.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION storage_guard_media_release() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF ((OLD.video_path IS NOT NULL AND NEW.video_path IS NULL) OR (OLD.media='file' AND NEW.media='metadata')) AND (
        EXISTS(SELECT 1 FROM storage_project_video_refs WHERE video_id=OLD.id)
        OR EXISTS(SELECT 1 FROM storage_render_video_refs WHERE video_id=OLD.id)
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

-- +goose Down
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
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION storage_guard_claimed_video() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.storage_purge_claimed_at IS NOT NULL AND
       ROW(NEW.protected,NEW.deleted_at,NEW.purge_after,NEW.channel_row_id,NEW.uploader,NEW.video_path,NEW.thumbnail_path,NEW.media,NEW.storage_purge_claimed_at)
       IS DISTINCT FROM
       ROW(OLD.protected,OLD.deleted_at,OLD.purge_after,OLD.channel_row_id,OLD.uploader,OLD.video_path,OLD.thumbnail_path,OLD.media,OLD.storage_purge_claimed_at)
       AND NOT (
           current_setting('rewind.cleanup_worker',true) IS NOT DISTINCT FROM 'on'
           AND NEW.media = 'metadata' AND NEW.storage_purge_claimed_at IS NULL
           AND NEW.deleted_at IS NULL AND NEW.purge_after IS NULL
           AND NEW.video_path IS NULL AND NEW.thumbnail_path IS NULL
           AND NEW.protected IS NOT DISTINCT FROM OLD.protected
           AND NEW.channel_row_id IS NOT DISTINCT FROM OLD.channel_row_id
           AND NEW.uploader IS NOT DISTINCT FROM OLD.uploader
       ) THEN
        RAISE EXCEPTION 'Video cleanup has already started' USING ERRCODE='check_violation', CONSTRAINT='storage_video_purge_claimed';
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd
ALTER TABLE storage_deletions DROP COLUMN confirmed;
