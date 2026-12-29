-- +goose Up
-- The dictionary is fixed for the lifetime of the arrays. Prefixes and
-- exact terms have distinct slots. All other queries use the full vectors.
CREATE TABLE library_rank_terms (
    slot integer PRIMARY KEY,
    query_text text NOT NULL UNIQUE
);

-- Use corpus frequency where available, with a starter vocabulary for a
-- new archive. Restrict generated tsquery input to plain alphabetic words.
WITH vocabulary AS (
    SELECT word, nentry FROM ts_stat('SELECT search FROM playable_transcripts')
    WHERE word ~ '^[[:alpha:]]{2,24}$'
    UNION ALL
    SELECT word,0 FROM unnest(string_to_array(
      'the you that this and for with are have what was can they from about not your but all would how there just like people when here more will know which because time', ' ')) AS seeds(word)
), words AS (
    SELECT word, row_number() OVER (ORDER BY max(nentry) DESC,word) AS n
    FROM vocabulary GROUP BY word ORDER BY max(nentry) DESC,word LIMIT 96
), terms AS (
    SELECT n,to_tsquery('simple', word || ':*')::text AS query_text FROM words
    UNION ALL
    SELECT n+96,to_tsquery('simple',word)::text FROM words WHERE n<=16
)
INSERT INTO library_rank_terms(slot,query_text)
SELECT row_number() OVER (ORDER BY min(n)),query_text FROM terms
GROUP BY query_text;

-- NULL distinguishes an absent term from a match with score zero. Store
-- the native float4 result, including positional and prefix semantics.
-- +goose StatementBegin
CREATE FUNCTION library_term_scores(doc tsvector, last_slot integer)
RETURNS real[] LANGUAGE sql STABLE AS $$
    SELECT array_agg(CASE WHEN doc @@ query_text::tsquery
                          THEN ts_rank_cd(doc,query_text::tsquery) END ORDER BY slot)
    FROM library_rank_terms WHERE slot<=last_slot
$$;
-- +goose StatementEnd

CREATE TABLE library_transcript_scores (
    transcript_id uuid PRIMARY KEY REFERENCES playable_transcripts(transcript_id) ON DELETE CASCADE,
    video_id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    scores real[] NOT NULL
);
-- Keep openings separate so a ranking scan reads only compact arrays.
CREATE TABLE library_transcript_openings (
    transcript_id uuid PRIMARY KEY REFERENCES playable_transcripts(transcript_id) ON DELETE CASCADE,
    opening text NOT NULL
);
CREATE TABLE library_chapter_scores (
    window_id uuid PRIMARY KEY REFERENCES library_chapters(window_id) ON DELETE CASCADE,
    video_id uuid NOT NULL,
    scores real[] NOT NULL
);

-- +goose StatementBegin
CREATE FUNCTION sync_library_transcript_score() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    -- Concatenate an empty vector once to expand a toasted value before
    -- evaluating the dictionary instead of decompressing it for every term.
    INSERT INTO library_transcript_scores(transcript_id,video_id,tenant_id,scores)
    VALUES(NEW.transcript_id,NEW.video_id,NEW.tenant_id,library_term_scores(NEW.search || ''::tsvector,112))
    ON CONFLICT (transcript_id) DO UPDATE SET video_id=excluded.video_id,
        tenant_id=excluded.tenant_id,scores=excluded.scores;
    INSERT INTO library_transcript_openings(transcript_id,opening)
    SELECT id,left(text,2201) FROM video_transcripts WHERE id=NEW.transcript_id
    ON CONFLICT (transcript_id) DO UPDATE SET opening=excluded.opening;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION sync_library_chapter_score() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO library_chapter_scores(window_id,video_id,scores)
    VALUES(NEW.window_id,NEW.video_id,library_term_scores(NEW.search || ''::tsvector,24))
    ON CONFLICT (window_id) DO UPDATE SET video_id=excluded.video_id,scores=excluded.scores;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER library_score_transcript AFTER INSERT OR UPDATE ON playable_transcripts
    FOR EACH ROW EXECUTE FUNCTION sync_library_transcript_score();
CREATE TRIGGER library_score_chapter AFTER INSERT OR UPDATE ON library_chapters
    FOR EACH ROW EXECUTE FUNCTION sync_library_chapter_score();

INSERT INTO library_transcript_scores(transcript_id,video_id,tenant_id,scores)
SELECT transcript_id,video_id,tenant_id,library_term_scores(search || ''::tsvector,112)
FROM playable_transcripts;
INSERT INTO library_transcript_openings(transcript_id,opening)
SELECT t.id,left(t.text,2201) FROM playable_transcripts pt
JOIN video_transcripts t ON t.id=pt.transcript_id;
INSERT INTO library_chapter_scores(window_id,video_id,scores)
SELECT window_id,video_id,library_term_scores(search || ''::tsvector,24) FROM library_chapters;

-- Only accept an opening when the complete, verified excerpt window used
-- by library_transcript_excerpt fits. Otherwise fall back to the source.
-- +goose StatementBegin
CREATE FUNCTION library_opening_excerpt(opening text, terms tsquery, raw_query text)
RETURNS text LANGUAGE plpgsql STABLE PARALLEL SAFE AS $$
DECLARE
    needle text := btrim(raw_query, ' "');
    pos integer;
BEGIN
    IF length(opening)<2201 THEN
        RETURN library_transcript_excerpt(opening,terms,raw_query);
    END IF;
    IF length(needle) BETWEEN 1 AND 160 AND raw_query !~ '(^|[[:space:]])-' THEN
        pos := strpos(lower(opening),lower(needle));
        IF pos BETWEEN 1 AND 1500 AND
            to_tsvector('simple',substring(opening FROM greatest(1,pos-240) FOR 700)) @@ terms THEN
            RETURN library_transcript_excerpt(opening,terms,raw_query);
        END IF;
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

ANALYZE library_rank_terms;
ANALYZE library_transcript_scores;
ANALYZE library_transcript_openings;
ANALYZE library_chapter_scores;

-- +goose Down
DROP TRIGGER library_score_chapter ON library_chapters;
DROP TRIGGER library_score_transcript ON playable_transcripts;
DROP FUNCTION library_opening_excerpt(text,tsquery,text);
DROP FUNCTION sync_library_chapter_score();
DROP FUNCTION sync_library_transcript_score();
DROP TABLE library_chapter_scores;
DROP TABLE library_transcript_openings;
DROP TABLE library_transcript_scores;
DROP FUNCTION library_term_scores(tsvector,integer);
DROP TABLE library_rank_terms;
