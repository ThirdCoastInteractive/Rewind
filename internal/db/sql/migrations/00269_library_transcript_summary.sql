-- +goose Up
-- Only the speech flag and the last cue end are needed for the library.
-- Keep these separate from the large transcript row and its search indexes.
CREATE TABLE library_transcript_summary (
    transcript_id uuid PRIMARY KEY REFERENCES video_transcripts(id) ON DELETE CASCADE,
    has_speech boolean NOT NULL,
    cue_end double precision NOT NULL
);

-- +goose StatementBegin
CREATE FUNCTION library_cue_summary(body text, cues jsonb)
RETURNS TABLE(has_speech boolean, cue_end double precision)
LANGUAGE sql IMMUTABLE AS $$
    WITH lines AS MATERIALIZED (
        SELECT value->>'text' AS caption,
               CASE WHEN jsonb_typeof(value->'end') = 'number'
                    THEN (value->>'end')::numeric END AS stop
        FROM jsonb_array_elements(CASE WHEN jsonb_typeof(cues) = 'array' THEN cues ELSE '[]'::jsonb END)
    )
    SELECT CASE WHEN EXISTS (SELECT FROM lines) THEN EXISTS (
        SELECT FROM lines WHERE lower(regexp_replace(btrim(coalesce(caption, ''), E' [](){}\t\r\n'), '\s+', ' ', 'g'))
            NOT IN ('no audio', 'blank_audio', 'blank audio', 'silence')
    ) ELSE lower(regexp_replace(btrim(body, E' [](){}\t\r\n'), '\s+', ' ', 'g'))
            NOT IN ('', 'no audio', 'blank_audio', 'blank audio', 'silence') END,
        greatest(0, max(stop) FILTER (WHERE stop BETWEEN 0 AND 1e100))::float8
    FROM lines
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION update_library_transcript_summary() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO library_transcript_summary (transcript_id, has_speech, cue_end)
    SELECT NEW.id, s.has_speech, s.cue_end FROM library_cue_summary(NEW.text, NEW.cues) s
    ON CONFLICT (transcript_id) DO UPDATE SET has_speech=excluded.has_speech, cue_end=excluded.cue_end;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER library_transcript_summary_change
    AFTER INSERT OR UPDATE OF text, cues ON video_transcripts
    FOR EACH ROW EXECUTE FUNCTION update_library_transcript_summary();

-- +goose Down
DROP TRIGGER library_transcript_summary_change ON video_transcripts;
DROP FUNCTION update_library_transcript_summary();
DROP FUNCTION library_cue_summary(text, jsonb);
DROP TABLE library_transcript_summary;
