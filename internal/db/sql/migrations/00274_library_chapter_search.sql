-- +goose Up
-- The full window table also holds stale analyses, shorts, evidence and
-- editorial metadata. Keep only current chapter vectors and timeline bounds
-- together for ranking and readiness scans. Visibility is checked on videos.
CREATE TABLE library_chapters (
    window_id uuid PRIMARY KEY REFERENCES context_windows(id) ON DELETE CASCADE,
    video_id uuid NOT NULL,
    start_ts double precision NOT NULL,
    end_ts double precision NOT NULL,
    search tsvector NOT NULL
);

-- +goose StatementBegin
CREATE FUNCTION sync_library_chapter() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.stale OR NEW.kind <> 'window' THEN
        DELETE FROM library_chapters WHERE window_id=NEW.id;
    ELSE
        INSERT INTO library_chapters(window_id,video_id,start_ts,end_ts,search)
        VALUES(NEW.id,NEW.video_id,NEW.start_ts,NEW.end_ts,NEW.search)
        ON CONFLICT (window_id) DO UPDATE SET
            video_id=excluded.video_id, start_ts=excluded.start_ts,
            end_ts=excluded.end_ts, search=excluded.search;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER library_chapter_insert AFTER INSERT ON context_windows
    FOR EACH ROW WHEN (NOT NEW.stale AND NEW.kind='window')
    EXECUTE FUNCTION sync_library_chapter();
CREATE TRIGGER library_chapter_edit AFTER UPDATE ON context_windows
    FOR EACH ROW WHEN ((OLD.kind='window' OR NEW.kind='window') AND
        (OLD.stale IS DISTINCT FROM NEW.stale OR OLD.kind IS DISTINCT FROM NEW.kind
         OR OLD.video_id IS DISTINCT FROM NEW.video_id OR OLD.start_ts IS DISTINCT FROM NEW.start_ts
         OR OLD.end_ts IS DISTINCT FROM NEW.end_ts OR OLD.search IS DISTINCT FROM NEW.search))
    EXECUTE FUNCTION sync_library_chapter();

INSERT INTO library_chapters(window_id,video_id,start_ts,end_ts,search)
SELECT id,video_id,start_ts,end_ts,search FROM context_windows WHERE NOT stale AND kind='window';

CREATE INDEX library_chapters_video_idx ON library_chapters(video_id,start_ts,end_ts);
CREATE INDEX library_chapters_search_gin ON library_chapters USING gin(search);
ANALYZE library_chapters;

-- +goose Down
DROP TRIGGER library_chapter_edit ON context_windows;
DROP TRIGGER library_chapter_insert ON context_windows;
DROP FUNCTION sync_library_chapter();
DROP TABLE library_chapters;
