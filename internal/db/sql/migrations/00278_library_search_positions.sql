-- +goose Up
-- Retain positions and weights for common three-letter groups. The set is
-- fixed until the next rebuild. Unsupported searches use the full vectors.
CREATE TABLE library_position_keys (prefix text PRIMARY KEY);
WITH frequencies AS (
    SELECT left(word,3) AS prefix,sum(nentry) AS hits
    FROM ts_stat('SELECT search FROM playable_transcripts')
    WHERE word ~ '^[a-z]{3}' GROUP BY 1
    UNION ALL
    SELECT substr(query_text,2,3),0
    FROM library_rank_terms WHERE query_text ~ '^''[a-z]{3}'
)
INSERT INTO library_position_keys
SELECT prefix FROM frequencies GROUP BY prefix ORDER BY max(hits) DESC,prefix LIMIT 192;

CREATE TABLE library_transcript_positions (
    prefix text NOT NULL,
    tenant_id uuid NOT NULL,
    transcript_id uuid NOT NULL REFERENCES playable_transcripts(transcript_id) ON DELETE CASCADE,
    video_id uuid NOT NULL,
    fragment text NOT NULL
);

-- Textual tsvector entries round-trip absolute positions. The tsvector
-- concatenation operator would shift the positions of each following word.
-- +goose StatementBegin
CREATE FUNCTION library_position_parts(doc tsvector)
RETURNS TABLE(prefix text,fragment text) LANGUAGE sql STABLE AS $$
    SELECT k.prefix,string_agg(array_to_tsvector(ARRAY[w.lexeme])::text ||
        CASE WHEN w.positions IS NULL THEN ''
             WHEN w.weights <@ ARRAY['D'] THEN ':' || array_to_string(w.positions,',')
             ELSE ':' || (SELECT string_agg(w.positions[i]::text || w.weights[i],',' ORDER BY i)
                          FROM generate_subscripts(w.positions,1) i)
        END,' ')
    FROM unnest(doc) w JOIN library_position_keys k ON k.prefix=left(w.lexeme,3)
    GROUP BY k.prefix
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION sync_library_positions() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='UPDATE' THEN
        IF NEW.search IS NOT DISTINCT FROM OLD.search AND NEW.video_id=OLD.video_id
           AND NEW.tenant_id=OLD.tenant_id THEN RETURN NEW; END IF;
        DELETE FROM library_transcript_positions WHERE transcript_id=NEW.transcript_id;
    END IF;
    INSERT INTO library_transcript_positions(prefix,tenant_id,transcript_id,video_id,fragment)
    SELECT prefix,NEW.tenant_id,NEW.transcript_id,NEW.video_id,fragment
    FROM library_position_parts(NEW.search);
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER library_position_change AFTER INSERT OR UPDATE ON playable_transcripts
    FOR EACH ROW EXECUTE FUNCTION sync_library_positions();

INSERT INTO library_transcript_positions(prefix,tenant_id,transcript_id,video_id,fragment)
SELECT k.prefix,t.tenant_id,t.transcript_id,t.video_id,k.fragment
FROM playable_transcripts t CROSS JOIN LATERAL library_position_parts(t.search) k
ORDER BY k.prefix,t.tenant_id,t.transcript_id;

CREATE UNIQUE INDEX library_positions_lookup ON library_transcript_positions(prefix,tenant_id,transcript_id);
CREATE INDEX library_positions_transcript ON library_transcript_positions(transcript_id);
ANALYZE library_transcript_positions;
ANALYZE library_position_keys;

-- Only simple positive conjunctions can use this intersection. Every
-- distinct prefix must be covered, including the final prefix search.
-- +goose StatementBegin
CREATE FUNCTION library_query_keys(compiled text) RETURNS text[] LANGUAGE sql STABLE AS $$
    WITH requested AS (
        SELECT DISTINCT left(word,3) AS prefix FROM unnest(string_to_array(compiled,' & ')) w(word)
        WHERE compiled COLLATE "C" ~ '^[a-z]{3,}( & [a-z]{3,}){0,3}:[*]$'
    )
    SELECT CASE WHEN count(*)=count(k.prefix) THEN array_agg(r.prefix) END
    FROM requested r LEFT JOIN library_position_keys k USING(prefix)
$$;
-- +goose StatementEnd

-- The original dense arrays cover the first 24 terms. Rarer matches
-- benefit from a sparse, ordered index instead of wider per-window arrays.
CREATE TABLE library_chapter_postings (
    slot integer NOT NULL,
    video_id uuid NOT NULL,
    window_id uuid NOT NULL REFERENCES library_chapters(window_id) ON DELETE CASCADE,
    score real NOT NULL
);

-- +goose StatementBegin
CREATE FUNCTION sync_library_chapter_postings() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='UPDATE' THEN
        IF NEW.search IS NOT DISTINCT FROM OLD.search AND NEW.video_id=OLD.video_id THEN RETURN NEW; END IF;
        DELETE FROM library_chapter_postings WHERE window_id=NEW.window_id;
    END IF;
    INSERT INTO library_chapter_postings(slot,video_id,window_id,score)
    SELECT slot,NEW.video_id,NEW.window_id,ts_rank_cd(NEW.search,query_text::tsquery)
    FROM library_rank_terms WHERE slot>24 AND NEW.search @@ query_text::tsquery;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER library_posting_change AFTER INSERT OR UPDATE ON library_chapters
    FOR EACH ROW EXECUTE FUNCTION sync_library_chapter_postings();
INSERT INTO library_chapter_postings(slot,video_id,window_id,score)
SELECT t.slot,c.video_id,c.window_id,ts_rank_cd(c.search,t.query_text::tsquery)
FROM library_rank_terms t JOIN library_chapters c ON c.search @@ t.query_text::tsquery
WHERE t.slot>24;
CREATE INDEX library_chapter_postings_lookup ON library_chapter_postings(slot,video_id,score DESC,window_id);
CREATE INDEX library_chapter_postings_window ON library_chapter_postings(window_id);
ANALYZE library_chapter_postings;

-- +goose Down
DROP TRIGGER library_posting_change ON library_chapters;
DROP FUNCTION sync_library_chapter_postings();
DROP TABLE library_chapter_postings;
DROP TRIGGER library_position_change ON playable_transcripts;
DROP FUNCTION sync_library_positions();
DROP FUNCTION library_query_keys(text);
DROP FUNCTION library_position_parts(tsvector);
DROP TABLE library_transcript_positions;
DROP TABLE library_position_keys;
