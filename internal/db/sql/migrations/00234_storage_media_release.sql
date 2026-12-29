-- +goose Up
ALTER TABLE storage_deletions ADD COLUMN cleanup_kind text NOT NULL DEFAULT 'delete'
    CHECK (cleanup_kind IN ('delete','media_release'));

-- Only the cleanup worker may clear a claimed video's paths during the final
-- metadata-only release transaction. Other writers remain blocked.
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
DROP TRIGGER storage_guard_claimed_video ON videos;
CREATE TRIGGER storage_guard_claimed_video BEFORE UPDATE OF protected,deleted_at,purge_after,channel_row_id,uploader,video_path,thumbnail_path,media,storage_purge_claimed_at ON videos
FOR EACH ROW EXECUTE FUNCTION storage_guard_claimed_video();

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM storage_deletions WHERE cleanup_kind='media_release'
               AND status NOT IN ('released','restored','preparation_failed_cleaned')) THEN
        RAISE EXCEPTION 'Finish or restore media releases before rolling back storage cleanup';
    END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION storage_guard_claimed_video() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.storage_purge_claimed_at IS NOT NULL AND
       ROW(NEW.protected,NEW.deleted_at,NEW.purge_after,NEW.channel_row_id,NEW.uploader,NEW.video_path,NEW.thumbnail_path)
       IS DISTINCT FROM
       ROW(OLD.protected,OLD.deleted_at,OLD.purge_after,OLD.channel_row_id,OLD.uploader,OLD.video_path,OLD.thumbnail_path) THEN
        RAISE EXCEPTION 'Video cleanup has already started' USING ERRCODE='check_violation', CONSTRAINT='storage_video_purge_claimed';
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd
DROP TRIGGER storage_guard_claimed_video ON videos;
CREATE TRIGGER storage_guard_claimed_video BEFORE UPDATE OF protected,deleted_at,purge_after,channel_row_id,uploader,video_path,thumbnail_path ON videos
FOR EACH ROW EXECUTE FUNCTION storage_guard_claimed_video();
ALTER TABLE storage_deletions DROP COLUMN cleanup_kind;
