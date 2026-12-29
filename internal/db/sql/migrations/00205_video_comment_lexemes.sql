-- +goose NO TRANSACTION
-- +goose Up
-- Catalog comment search used to probe every metadata video's comments.
-- comment_lexemes is the set of lexemes on that video, without positions.
-- A single term, a prefix, or an OR of positive terms matches this set exactly.
-- AND, phrases, and negation still check the original comment tsvectors.
-- Each backfill bucket is its own transaction so comment writes are blocked
-- for one pass over the heap, not for all eight.

ALTER TABLE videos
    ADD COLUMN IF NOT EXISTS comment_lexemes tsvector NOT NULL DEFAULT ''::tsvector;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION rewind_refresh_comment_lexemes(ids uuid[]) RETURNS void
LANGUAGE sql AS $$
    UPDATE videos v
    SET comment_lexemes = COALESCE(built.tsv, ''::tsvector)
    FROM unnest(ids) AS touched(id)
    LEFT JOIN (
        SELECT lex.video_id,
               to_tsvector('simple', string_agg(lex.lexeme, ' ')) AS tsv
        FROM (
            SELECT DISTINCT c.video_id, u.lexeme
            FROM video_comments c
            JOIN unnest(ids) AS touched(id) ON touched.id = c.video_id
            CROSS JOIN LATERAL unnest(c.search) AS u(lexeme, positions, weights)
            WHERE u.lexeme <> ''
        ) lex
        GROUP BY lex.video_id
    ) built ON built.video_id = touched.id
    WHERE v.id = touched.id;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION video_comments_refresh_lexemes_ins() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    ids uuid[];
BEGIN
    SELECT array_agg(DISTINCT video_id) INTO ids FROM new_rows;
    IF ids IS NOT NULL THEN
        PERFORM rewind_refresh_comment_lexemes(ids);
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION video_comments_refresh_lexemes_upd() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    ids uuid[];
BEGIN
    SELECT array_agg(DISTINCT video_id) INTO ids
    FROM (
        SELECT n.video_id
        FROM new_rows n
        JOIN old_rows o ON o.id = n.id
        WHERE n.search IS DISTINCT FROM o.search
           OR n.video_id IS DISTINCT FROM o.video_id
        UNION
        SELECT o.video_id
        FROM old_rows o
        JOIN new_rows n ON n.id = o.id
        WHERE n.video_id IS DISTINCT FROM o.video_id
    ) changed;
    IF ids IS NOT NULL THEN
        PERFORM rewind_refresh_comment_lexemes(ids);
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION video_comments_refresh_lexemes_del() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    ids uuid[];
BEGIN
    SELECT array_agg(DISTINCT video_id) INTO ids FROM old_rows;
    IF ids IS NOT NULL THEN
        PERFORM rewind_refresh_comment_lexemes(ids);
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

DROP TRIGGER IF EXISTS video_comments_comment_lexemes_insert ON video_comments;
CREATE TRIGGER video_comments_comment_lexemes_insert
    AFTER INSERT ON video_comments
    REFERENCING NEW TABLE AS new_rows
    FOR EACH STATEMENT
    EXECUTE FUNCTION video_comments_refresh_lexemes_ins();

DROP TRIGGER IF EXISTS video_comments_comment_lexemes_update ON video_comments;
CREATE TRIGGER video_comments_comment_lexemes_update
    AFTER UPDATE ON video_comments
    REFERENCING OLD TABLE AS old_rows NEW TABLE AS new_rows
    FOR EACH STATEMENT
    EXECUTE FUNCTION video_comments_refresh_lexemes_upd();

DROP TRIGGER IF EXISTS video_comments_comment_lexemes_delete ON video_comments;
CREATE TRIGGER video_comments_comment_lexemes_delete
    AFTER DELETE ON video_comments
    REFERENCING OLD TABLE AS old_rows
    FOR EACH STATEMENT
    EXECUTE FUNCTION video_comments_refresh_lexemes_del();

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION catalog_comment_video_ids(q tsquery, qtext text)
RETURNS TABLE(video_id uuid)
LANGUAGE plpgsql STABLE AS $$
DECLARE
    ids uuid[];
BEGIN
    IF q IS NULL OR qtext IS NULL OR btrim(qtext) = '' THEN
        RETURN;
    END IF;
    -- The union has no positions and mixes every comment. Phrases and
    -- negation are not safe on it. AND is a superset, so confirm one comment.
    -- The partial GIN index requires comment_lexemes <> ''. @@ does not imply
    -- that, and without it the planner seq-scans and detoasts every vector.
    -- EXECUTE replans under the seq-scan setting just changed. A cached
    -- static plan would ignore that setting on later calls.
    IF position('!' IN qtext) > 0 OR position('<->' IN qtext) > 0 THEN
        RETURN QUERY EXECUTE $q$
            SELECT DISTINCT c.video_id
            FROM video_comments c
            JOIN videos v ON v.id = c.video_id
            WHERE v.media = 'metadata'
              AND c.search @@ $1
        $q$ USING q;
        RETURN;
    END IF;
    PERFORM set_config('enable_seqscan', 'off', true);
    IF position('&' IN qtext) > 0 THEN
        -- Correlated EXISTS while seq scans are disabled repeated the comment
        -- GIN bitmap once per candidate. Collect the lexeme hits, then probe
        -- those videos once with seq scans restored. Two common words can
        -- still put almost every commented video in that list; confirming
        -- one comment then has to read the comment index and can take
        -- tens of seconds. A direct comment GIN scan of the same tsquery
        -- did not finish faster.
        EXECUTE $q$
            SELECT COALESCE(array_agg(v.id), '{}'::uuid[])
            FROM videos v
            WHERE v.media = 'metadata'
              AND v.comment_lexemes <> ''::tsvector
              AND v.comment_lexemes @@ $1
        $q$ INTO ids USING q;
        PERFORM set_config('enable_seqscan', 'on', true);
        RETURN QUERY EXECUTE $q$
            SELECT DISTINCT c.video_id
            FROM video_comments c
            WHERE c.video_id = ANY ($1)
              AND c.search @@ $2
        $q$ USING ids, q;
        RETURN;
    END IF;
    RETURN QUERY EXECUTE $q$
        SELECT v.id
        FROM videos v
        WHERE v.media = 'metadata'
          AND v.comment_lexemes <> ''::tsvector
          AND v.comment_lexemes @@ $1
    $q$ USING q;
    PERFORM set_config('enable_seqscan', 'on', true);
END;
$$;
-- +goose StatementEnd

-- Transcript catalog matches need the GIN index. Joining videos first makes
-- the planner seq-scan video_transcripts, and a selective term then detoasts
-- every transcript. A term that matches almost every row stays slow either
-- way, because the bitmap rechecks those toasted vectors.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION catalog_transcript_video_ids(q tsquery)
RETURNS TABLE(video_id uuid)
LANGUAGE plpgsql STABLE AS $$
BEGIN
    IF q IS NULL THEN
        RETURN;
    END IF;
    PERFORM set_config('enable_seqscan', 'off', true);
    RETURN QUERY EXECUTE $q$
        SELECT DISTINCT t.video_id
        FROM video_transcripts t
        JOIN videos v ON v.id = t.video_id
        WHERE v.media = 'metadata'
          AND t.search @@ $1
    $q$ USING q;
    PERFORM set_config('enable_seqscan', 'on', true);
END;
$$;
-- +goose StatementEnd

-- One eighth of this aggregate spilled about 54MB and finished in five
-- minutes. The full distinct set exceeds a 2GB temp cap, so each statement
-- reads the comment heap again and keeps one hash bucket. temp_file_limit
-- is kilobytes. A later apply skips the scan once the GIN index exists.
SET work_mem = '256MB';
SET maintenance_work_mem = '256MB';
SET max_parallel_workers_per_gather = 0;
SET statement_timeout = 0;
SET temp_file_limit = 2097152;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION rewind_backfill_comment_lexeme_bucket(bucket integer) RETURNS void
LANGUAGE plpgsql AS $$
BEGIN
    IF bucket < 0 OR bucket > 7 THEN
        RAISE EXCEPTION 'comment lexeme bucket must be 0..7';
    END IF;
    IF EXISTS (
        SELECT 1
        FROM pg_class
        WHERE relname = 'videos_comment_lexemes_gin'
          AND relkind = 'i'
    ) THEN
        RETURN;
    END IF;

    LOCK TABLE video_comments IN SHARE ROW EXCLUSIVE MODE;

    UPDATE videos v
    SET comment_lexemes = built.tsv
    FROM (
        SELECT lex.video_id,
               to_tsvector('simple', string_agg(lex.lexeme, ' ')) AS tsv
        FROM (
            SELECT DISTINCT c.video_id, u.lexeme
            FROM video_comments c
            CROSS JOIN LATERAL unnest(c.search) AS u(lexeme, positions, weights)
            WHERE u.lexeme <> ''
              AND (hashtext(c.video_id::text) & 7) = bucket
        ) lex
        GROUP BY lex.video_id
    ) built
    WHERE v.id = built.video_id
      AND built.tsv IS NOT NULL;

    RAISE NOTICE 'comment lexeme bucket % done', bucket;
END
$$;
-- +goose StatementEnd

SELECT rewind_backfill_comment_lexeme_bucket(0);
SELECT rewind_backfill_comment_lexeme_bucket(1);
SELECT rewind_backfill_comment_lexeme_bucket(2);
SELECT rewind_backfill_comment_lexeme_bucket(3);
SELECT rewind_backfill_comment_lexeme_bucket(4);
SELECT rewind_backfill_comment_lexeme_bucket(5);
SELECT rewind_backfill_comment_lexeme_bucket(6);
SELECT rewind_backfill_comment_lexeme_bucket(7);

CREATE INDEX IF NOT EXISTS videos_comment_lexemes_gin
    ON videos USING GIN (comment_lexemes)
    WHERE media = 'metadata' AND comment_lexemes <> ''::tsvector;

ANALYZE videos (comment_lexemes);

DROP FUNCTION IF EXISTS rewind_backfill_comment_lexeme_bucket(integer);

-- +goose Down
DROP INDEX IF EXISTS videos_comment_lexemes_gin;
DROP TRIGGER IF EXISTS video_comments_comment_lexemes_insert ON video_comments;
DROP TRIGGER IF EXISTS video_comments_comment_lexemes_update ON video_comments;
DROP TRIGGER IF EXISTS video_comments_comment_lexemes_delete ON video_comments;
DROP FUNCTION IF EXISTS catalog_transcript_video_ids(tsquery);
DROP FUNCTION IF EXISTS catalog_comment_video_ids(tsquery, text);
DROP FUNCTION IF EXISTS video_comments_refresh_lexemes_ins();
DROP FUNCTION IF EXISTS video_comments_refresh_lexemes_upd();
DROP FUNCTION IF EXISTS video_comments_refresh_lexemes_del();
DROP FUNCTION IF EXISTS rewind_backfill_comment_lexeme_bucket(integer);
DROP FUNCTION IF EXISTS rewind_refresh_comment_lexemes(uuid[]);
ALTER TABLE videos DROP COLUMN IF EXISTS comment_lexemes;
