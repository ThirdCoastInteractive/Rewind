-- +goose Up
-- Show and channel names can be common in titles even when they are
-- rare in conversation. Keep this extension bounded and reversible.
LOCK TABLE playable_transcripts IN SHARE ROW EXCLUSIVE MODE;
ALTER TABLE library_position_keys ADD COLUMN title_only boolean NOT NULL DEFAULT false;
INSERT INTO library_position_keys(prefix,title_only)
SELECT left(word,3),true
FROM ts_stat('SELECT to_tsvector(''simple'',coalesce(title,'''')) FROM videos
              WHERE deleted_at IS NULL AND media <> ''metadata''')
WHERE word ~ '^[a-z]{3}'
GROUP BY 1 ORDER BY sum(nentry) DESC,1 LIMIT 64
ON CONFLICT DO NOTHING;

INSERT INTO library_transcript_positions(prefix,tenant_id,transcript_id,video_id,fragment)
SELECT p.prefix,t.tenant_id,t.transcript_id,t.video_id,p.fragment
FROM playable_transcripts t CROSS JOIN LATERAL library_position_parts(t.search) p
JOIN library_position_keys k ON k.prefix=p.prefix AND k.title_only
ORDER BY p.prefix,t.tenant_id,t.transcript_id;
ANALYZE library_position_keys;
ANALYZE library_transcript_positions;

-- Only a single positive, fully quoted phrase can take this path.
-- The caller verifies adjacency and ranks using the original tsquery.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION library_query_keys(compiled text) RETURNS text[] LANGUAGE sql STABLE AS $$
    WITH requested AS (
        SELECT DISTINCT left(word,3) AS prefix
        FROM unnest(string_to_array(replace(btrim(compiled,'()'),' <-> ',' & '),' & ')) w(word)
        WHERE compiled COLLATE "C" ~ '^[a-z]{3,}( & [a-z]{3,}){0,3}:[*]$'
           OR compiled COLLATE "C" ~ '^[(][a-z]{3,}( <-> [a-z]{3,}){1,3}[)]$'
    )
    SELECT CASE WHEN count(*)=count(k.prefix) THEN array_agg(r.prefix) END
    FROM requested r LEFT JOIN library_position_keys k USING(prefix)
$$;
-- +goose StatementEnd

-- +goose Down
LOCK TABLE playable_transcripts IN SHARE ROW EXCLUSIVE MODE;
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION library_query_keys(compiled text) RETURNS text[] LANGUAGE sql STABLE AS $$
    WITH requested AS (
        SELECT DISTINCT left(word,3) AS prefix FROM unnest(string_to_array(compiled,' & ')) w(word)
        WHERE compiled COLLATE "C" ~ '^[a-z]{3,}( & [a-z]{3,}){0,3}:[*]$'
    )
    SELECT CASE WHEN count(*)=count(k.prefix) THEN array_agg(r.prefix) END
    FROM requested r LEFT JOIN library_position_keys k USING(prefix)
$$;
-- +goose StatementEnd
DELETE FROM library_transcript_positions p USING library_position_keys k
WHERE k.title_only AND k.prefix=p.prefix;
DELETE FROM library_position_keys WHERE title_only;
ALTER TABLE library_position_keys DROP COLUMN title_only;
