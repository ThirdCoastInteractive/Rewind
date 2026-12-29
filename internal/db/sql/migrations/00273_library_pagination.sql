-- +goose Up
-- A small, transactionally consistent version vector. A writer holds one
-- free slot until commit. Independent writers need not serialize on a single
-- shared counter. An aborted transaction cannot invalidate or publish a page.
CREATE TABLE library_page_versions (
    slot integer PRIMARY KEY,
    version bigint NOT NULL DEFAULT 0
);
INSERT INTO library_page_versions(slot) SELECT generate_series(0,127);

-- +goose StatementBegin
CREATE FUNCTION invalidate_library_pages() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    chosen integer;
BEGIN
    -- Reuse the same slot across nested triggers and bulk statements.
    IF current_setting('rewind.library_invalidated', true) = 'yes' THEN
        RETURN NULL;
    END IF;
    SELECT slot INTO chosen FROM library_page_versions
    ORDER BY (slot + pg_backend_pid()) % 128
    LIMIT 1 FOR UPDATE SKIP LOCKED;
    UPDATE library_page_versions SET version=version+1 WHERE slot=coalesce(chosen,0);
    PERFORM set_config('rewind.library_invalidated','yes',true);
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER library_page_change AFTER INSERT OR UPDATE OF id,deleted_at,media,tenant_id,created_at,title,description,src,uploader,tags,channel_id,channel_row_id,duration_seconds,upload_date,file_size,assets_status,comment_lexemes,search OR DELETE OR TRUNCATE ON videos FOR EACH STATEMENT EXECUTE FUNCTION invalidate_library_pages();
CREATE TRIGGER library_page_change AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON video_transcripts FOR EACH STATEMENT EXECUTE FUNCTION invalidate_library_pages();
CREATE TRIGGER library_page_change AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON user_videos FOR EACH STATEMENT EXECUTE FUNCTION invalidate_library_pages();
CREATE TRIGGER library_page_change AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON video_tags FOR EACH STATEMENT EXECUTE FUNCTION invalidate_library_pages();
CREATE TRIGGER library_page_change AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON clips FOR EACH STATEMENT EXECUTE FUNCTION invalidate_library_pages();
CREATE TRIGGER library_page_change AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON markers FOR EACH STATEMENT EXECUTE FUNCTION invalidate_library_pages();
CREATE TRIGGER library_page_change AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON context_windows FOR EACH STATEMENT EXECUTE FUNCTION invalidate_library_pages();
CREATE TRIGGER library_page_change AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON video_comments FOR EACH STATEMENT EXECUTE FUNCTION invalidate_library_pages();
CREATE TRIGGER library_page_change AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON video_shows FOR EACH STATEMENT EXECUTE FUNCTION invalidate_library_pages();
CREATE TRIGGER library_page_change AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON channels FOR EACH STATEMENT EXECUTE FUNCTION invalidate_library_pages();
CREATE TRIGGER library_page_change AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON video_processing_deadzones FOR EACH STATEMENT EXECUTE FUNCTION invalidate_library_pages();
CREATE TRIGGER library_page_change AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON library_transcript_summary FOR EACH STATEMENT EXECUTE FUNCTION invalidate_library_pages();

-- +goose Down
DROP TRIGGER library_page_change ON videos;
DROP TRIGGER library_page_change ON video_transcripts;
DROP TRIGGER library_page_change ON user_videos;
DROP TRIGGER library_page_change ON video_tags;
DROP TRIGGER library_page_change ON clips;
DROP TRIGGER library_page_change ON markers;
DROP TRIGGER library_page_change ON context_windows;
DROP TRIGGER library_page_change ON video_comments;
DROP TRIGGER library_page_change ON video_shows;
DROP TRIGGER library_page_change ON channels;
DROP TRIGGER library_page_change ON video_processing_deadzones;
DROP TRIGGER library_page_change ON library_transcript_summary;
DROP FUNCTION invalidate_library_pages();
DROP TABLE library_page_versions;
