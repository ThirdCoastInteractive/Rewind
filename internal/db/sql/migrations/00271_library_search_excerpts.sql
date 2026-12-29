-- +goose NO TRANSACTION
-- +goose Up
-- The catalog's lexeme index only covers metadata. Keep the playable set
-- separate so ordinary comment searches don't read every stored word union.
CREATE INDEX CONCURRENTLY IF NOT EXISTS videos_playable_comment_lexemes_gin
    ON videos USING GIN (comment_lexemes)
    WHERE deleted_at IS NULL AND media <> 'metadata' AND comment_lexemes <> ''::tsvector;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION library_transcript_excerpt(body text, terms tsquery, raw_query text)
RETURNS text LANGUAGE plpgsql STABLE PARALLEL SAFE AS $$
DECLARE
    needle text := btrim(raw_query, ' "');
    pos integer;
    fragment text;
BEGIN
    -- ts_headline parses the whole document even for a single fragment.
    -- Try a short window for a literal hit. A substring is only a hint:
    -- verify the same tsquery before accepting the excerpt. Complex queries
    -- and non-contiguous matches still use the full transcript.
    IF octet_length(body) > 2048 AND length(needle) BETWEEN 1 AND 160
        AND raw_query !~ '(^|[[:space:]])-' THEN
        pos := strpos(lower(body), lower(needle));
        IF pos > 0 THEN
            fragment := substring(body FROM greatest(1, pos - 240) FOR 700);
            IF NOT (to_tsvector('simple', fragment) @@ terms) THEN
                fragment := NULL;
            END IF;
        END IF;
    END IF;
    RETURN regexp_replace(regexp_replace(
        ts_headline('simple', coalesce(fragment, body), terms, 'MaxWords=24, MinWords=10, MaxFragments=1'),
        '</?b>', '', 'g'), '\s+', ' ', 'g');
END;
$$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION IF EXISTS library_transcript_excerpt(text, tsquery, text);
DROP INDEX CONCURRENTLY IF EXISTS videos_playable_comment_lexemes_gin;
