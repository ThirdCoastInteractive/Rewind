-- +goose Up
-- Store the existing positional vectors only. Keep the full archive and its
-- index intact for catalog and research searches.
CREATE TABLE playable_transcripts (
    transcript_id uuid PRIMARY KEY REFERENCES video_transcripts(id) ON DELETE CASCADE,
    video_id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    search tsvector NOT NULL,
    revision bigserial NOT NULL
);

-- Install triggers and seed in one transaction. The source rows cannot change
-- between seeding the index and enabling incremental updates.
-- +goose StatementBegin
CREATE FUNCTION sync_playable_transcript() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    owner_id uuid;
BEGIN
    -- Serialize with promotion, deletion and workspace moves on the parent.
    SELECT CASE WHEN deleted_at IS NULL AND media <> 'metadata' THEN tenant_id END
    INTO owner_id FROM videos WHERE id = NEW.video_id FOR NO KEY UPDATE;
    IF owner_id IS NOT NULL THEN
        INSERT INTO playable_transcripts(transcript_id,video_id,tenant_id,search)
        VALUES(NEW.id,NEW.video_id,owner_id,NEW.search)
        ON CONFLICT (transcript_id) DO UPDATE SET
            video_id=excluded.video_id, tenant_id=excluded.tenant_id,
            search=excluded.search, revision=excluded.revision;
    ELSE
        DELETE FROM playable_transcripts WHERE transcript_id=NEW.id;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION sync_playable_video() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM playable_transcripts WHERE video_id=NEW.id;
    IF NEW.deleted_at IS NULL AND NEW.media <> 'metadata' THEN
        INSERT INTO playable_transcripts(transcript_id,video_id,tenant_id,search)
        SELECT id,video_id,NEW.tenant_id,search FROM video_transcripts WHERE video_id=NEW.id;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER playable_transcript_change
    AFTER INSERT OR UPDATE OF video_id,search,text ON video_transcripts
    FOR EACH ROW EXECUTE FUNCTION sync_playable_transcript();

CREATE TRIGGER playable_video_change
    AFTER UPDATE OF deleted_at,media,tenant_id ON videos
    FOR EACH ROW WHEN (OLD.deleted_at IS DISTINCT FROM NEW.deleted_at
        OR OLD.media IS DISTINCT FROM NEW.media OR OLD.tenant_id IS DISTINCT FROM NEW.tenant_id)
    EXECUTE FUNCTION sync_playable_video();

INSERT INTO playable_transcripts(transcript_id,video_id,tenant_id,search)
SELECT t.id,t.video_id,v.tenant_id,t.search
FROM video_transcripts t JOIN videos v ON v.id=t.video_id
WHERE v.deleted_at IS NULL AND v.media <> 'metadata';

CREATE INDEX playable_transcripts_video_idx ON playable_transcripts(video_id);
CREATE INDEX playable_transcripts_revision_idx ON playable_transcripts(tenant_id,revision);
CREATE INDEX playable_transcripts_search_gin ON playable_transcripts USING gin(search);
ANALYZE playable_transcripts;

-- +goose Down
DROP TRIGGER playable_video_change ON videos;
DROP TRIGGER playable_transcript_change ON video_transcripts;
DROP FUNCTION sync_playable_video();
DROP FUNCTION sync_playable_transcript();
DROP TABLE playable_transcripts;
