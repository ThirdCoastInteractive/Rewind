-- +goose Up
-- Track each dependency separately. A clip edit, for instance, affects an
-- activity sort but not the order or excerpts of a transcript search.
ALTER TABLE library_page_versions ADD COLUMN sources jsonb NOT NULL DEFAULT '{}';

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION invalidate_library_pages() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    source_name text := coalesce(TG_ARGV[0], TG_TABLE_NAME);
    flag text := 'rewind.library_changed_' || source_name;
    chosen integer;
BEGIN
    IF current_setting(flag,true)='yes' THEN
        RETURN NULL;
    END IF;
    chosen := nullif(current_setting('rewind.library_slot',true),'')::integer;
    IF chosen IS NULL THEN
        SELECT slot INTO chosen FROM library_page_versions
        ORDER BY (slot + pg_backend_pid()) % 128
        LIMIT 1 FOR UPDATE SKIP LOCKED;
        chosen := coalesce(chosen,0);
        PERFORM set_config('rewind.library_slot',chosen::text,true);
    END IF;
    UPDATE library_page_versions SET version=version+1,
        sources=jsonb_set(sources,ARRAY[source_name],to_jsonb(version+1))
    WHERE slot=chosen;
    PERFORM set_config(flag,'yes',true);
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- Ignore background metadata refreshes and empty worker claims.
DROP TRIGGER library_page_change ON videos;
CREATE TRIGGER library_page_change AFTER INSERT OR DELETE OR TRUNCATE ON videos
    FOR EACH STATEMENT EXECUTE FUNCTION invalidate_library_pages();
CREATE TRIGGER library_video_edit AFTER UPDATE OF id,deleted_at,media,tenant_id,created_at,
    title,description,src,uploader,tags,channel_id,channel_row_id,duration_seconds,
    upload_date,file_size,comment_lexemes,search ON videos
    FOR EACH ROW WHEN (OLD.media <> 'metadata' OR NEW.media <> 'metadata')
    EXECUTE FUNCTION invalidate_library_pages();
CREATE TRIGGER library_asset_edit AFTER UPDATE OF assets_status ON videos
    FOR EACH ROW WHEN (OLD.media <> 'metadata' OR NEW.media <> 'metadata')
    EXECUTE FUNCTION invalidate_library_pages('assets');

-- +goose Down
DROP TRIGGER library_asset_edit ON videos;
DROP TRIGGER library_video_edit ON videos;
DROP TRIGGER library_page_change ON videos;
CREATE TRIGGER library_page_change AFTER INSERT OR UPDATE OF id,deleted_at,media,tenant_id,created_at,title,description,src,uploader,tags,channel_id,channel_row_id,duration_seconds,upload_date,file_size,assets_status,comment_lexemes,search OR DELETE OR TRUNCATE ON videos FOR EACH STATEMENT EXECUTE FUNCTION invalidate_library_pages();
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION invalidate_library_pages() RETURNS trigger LANGUAGE plpgsql AS $$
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
ALTER TABLE library_page_versions DROP COLUMN sources;
