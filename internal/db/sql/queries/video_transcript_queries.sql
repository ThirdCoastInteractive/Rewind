-- UpsertVideoTranscript stores (or updates) a transcript for a video+lang.
-- name: UpsertVideoTranscript :exec
INSERT INTO video_transcripts (
    video_id,
    lang,
    format,
    text,
    search,
    raw,
    cues,
    source,
    updated_at
)
SELECT
    sqlc.arg(video_id),
    sqlc.arg(lang)::language_tag,
    sqlc.arg(format),
    sqlc.arg(text),
    to_tsvector('simple'::regconfig, coalesce(sqlc.arg(text), '')),
    sqlc.arg(raw),
    COALESCE(sqlc.arg(cues)::jsonb, '[]'::jsonb),
    COALESCE(NULLIF(sqlc.arg(source), ''), 'unknown'),
    NOW()

WHERE NOT EXISTS (
 SELECT 1 FROM video_transcripts current
 WHERE current.video_id=sqlc.arg(video_id) AND current.lang=sqlc.arg(lang)::language_tag
 AND (current.format,current.text,current.raw,current.cues) IS NOT DISTINCT FROM
 (sqlc.arg(format),sqlc.arg(text),sqlc.arg(raw),COALESCE(sqlc.arg(cues)::jsonb,'[]'::jsonb))
)
ON CONFLICT (video_id, lang)
DO UPDATE SET
    format = EXCLUDED.format,
    text = EXCLUDED.text,
    search = EXCLUDED.search,
    raw = EXCLUDED.raw,
    cues = EXCLUDED.cues,
    source = EXCLUDED.source,
    coverage = NULL,
    updated_at = NOW()
WHERE (video_transcripts.format,video_transcripts.text,video_transcripts.raw,video_transcripts.cues)
 IS DISTINCT FROM (EXCLUDED.format,EXCLUDED.text,EXCLUDED.raw,EXCLUDED.cues);

-- GetVideoTranscript returns one transcript for a video (any language).
-- name: GetVideoTranscript :one
SELECT * FROM video_transcripts
WHERE video_id = sqlc.arg(video_id)
  AND lang::text NOT LIKE '%-x-ytauto'
ORDER BY CASE WHEN lang::text = 'en' THEN 0 ELSE 1 END, lang
LIMIT 1;

-- GetVideoTranscriptCues returns cue JSON only. Preview clips the array in Go.
-- name: GetVideoTranscriptCues :one
SELECT cues FROM video_transcripts
WHERE video_id = sqlc.arg(video_id)
  AND lang::text NOT LIKE '%-x-ytauto'
ORDER BY CASE WHEN lang::text = 'en' THEN 0 ELSE 1 END, lang
LIMIT 1;

-- SearchTranscripts finds videos whose cleaned transcript matches tsquery.
-- phrase skips tsquery and keeps videos with an exact case-insensitive cue substring.
-- Optional uploader restricts to one channel. date_from/date_to compare videos.upload_date.
-- The tsquery arm is a top-level @@ so video_transcripts_search_gin can drive it.
-- Each arm is gated and LIMITed before ts_rank_cd. A common phrase does not rank
-- every hit, and the phrase scan does not run unless phrase is true.
-- name: SearchTranscripts :many
WITH ts_hits AS MATERIALIZED (
    SELECT page.video_id, page.title, page.uploader, page.media, page.duration_seconds, page.upload_date, page.lang
    FROM (SELECT 1 WHERE NOT sqlc.arg(phrase)::boolean AND btrim(sqlc.arg(tsquery)::text) <> '') gate
    CROSS JOIN LATERAL (
        SELECT vt.video_id, v.title, v.uploader, v.media, v.duration_seconds, v.upload_date, vt.lang
        FROM video_transcripts vt
        JOIN videos v ON v.id = vt.video_id
        LEFT JOIN channels ch ON ch.id = v.channel_row_id
        WHERE vt.search @@ to_tsquery('simple', sqlc.arg(tsquery))
          AND (sqlc.narg('video_id')::uuid IS NULL OR v.id = sqlc.narg('video_id'))
          AND (sqlc.narg('uploader')::text IS NULL OR v.uploader = sqlc.narg('uploader'))
          AND (sqlc.narg('creator_id')::uuid IS NULL OR ch.creator_id = sqlc.narg('creator_id'))
          AND (sqlc.narg('channel_id')::uuid IS NULL OR ch.id = sqlc.narg('channel_id'))
          AND (sqlc.narg('tenant_id')::uuid IS NULL OR v.tenant_id = sqlc.narg('tenant_id'))
          AND (sqlc.narg('date_from')::date IS NULL OR v.upload_date >= sqlc.narg('date_from')::date)
          AND (sqlc.narg('date_to')::date IS NULL OR v.upload_date <= sqlc.narg('date_to')::date)
          AND vt.lang::text NOT LIKE '%-x-ytauto'
        ORDER BY vt.video_id, vt.lang
        LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset)
    ) page
),
phrase_hits AS MATERIALIZED (
    SELECT page.video_id, page.title, page.uploader, page.media, page.duration_seconds, page.upload_date, page.lang
    FROM (SELECT 1 WHERE sqlc.arg(phrase)::boolean) gate
    CROSS JOIN LATERAL (
        SELECT vt.video_id, v.title, v.uploader, v.media, v.duration_seconds, v.upload_date, vt.lang
        FROM video_transcripts vt
        JOIN videos v ON v.id = vt.video_id
        LEFT JOIN channels ch ON ch.id = v.channel_row_id
        WHERE jsonb_typeof(vt.cues) = 'array'
          AND EXISTS (
            SELECT 1
            FROM jsonb_array_elements(vt.cues) AS elem
            WHERE EXISTS (
              SELECT 1
              FROM unnest(COALESCE(sqlc.arg(phrase_texts)::text[], ARRAY[]::text[])) AS phrase_text
              WHERE btrim(phrase_text) <> ''
                AND strpos(lower(COALESCE(elem->>'text', '')), lower(phrase_text)) > 0
            )
          )
          AND (sqlc.narg('video_id')::uuid IS NULL OR v.id = sqlc.narg('video_id'))
          AND (sqlc.narg('uploader')::text IS NULL OR v.uploader = sqlc.narg('uploader'))
          AND (sqlc.narg('creator_id')::uuid IS NULL OR ch.creator_id = sqlc.narg('creator_id'))
          AND (sqlc.narg('channel_id')::uuid IS NULL OR ch.id = sqlc.narg('channel_id'))
          AND (sqlc.narg('tenant_id')::uuid IS NULL OR v.tenant_id = sqlc.narg('tenant_id'))
          AND (sqlc.narg('date_from')::date IS NULL OR v.upload_date >= sqlc.narg('date_from')::date)
          AND (sqlc.narg('date_to')::date IS NULL OR v.upload_date <= sqlc.narg('date_to')::date)
          AND vt.lang::text NOT LIKE '%-x-ytauto'
        ORDER BY vt.video_id, vt.lang
        LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset)
    ) page
)
SELECT page.video_id, page.title, page.uploader, page.media, page.duration_seconds, page.upload_date, page.lang,
       CASE
         WHEN sqlc.arg(phrase)::boolean OR btrim(sqlc.arg(tsquery)::text) = '' THEN 0::real
         ELSE ts_rank_cd(vt.search, to_tsquery('simple', sqlc.arg(tsquery)))
       END AS rank,
       0::bigint AS total_video_count
FROM (
    SELECT * FROM ts_hits
    UNION ALL
    SELECT * FROM phrase_hits
) page
JOIN video_transcripts vt ON vt.video_id = page.video_id AND vt.lang = page.lang
-- Continuation offsets refer to candidate rows, so keep the same ordering
-- before and after LIMIT. Ranking this page again skips/repeats candidates.
ORDER BY page.video_id, page.lang;

-- name: GetVideoTranscriptsBatch :many
SELECT DISTINCT ON(video_id) * FROM video_transcripts WHERE video_id=ANY(sqlc.arg(video_ids)::uuid[])
  AND lang::text NOT LIKE '%-x-ytauto'
ORDER BY video_id,CASE WHEN lang::text='en' THEN 0 ELSE 1 END,lang;

-- name: GetVideoTranscriptByLanguage :one
SELECT * FROM video_transcripts WHERE video_id = sqlc.arg(video_id) AND lang = sqlc.arg(lang);

-- name: GetLibraryEvidence :many
SELECT v.id,
COALESCE((SELECT t.cues FROM video_transcripts t WHERE t.video_id=v.id AND t.lang::text NOT LIKE '%-x-ytauto' AND t.search @@ to_tsquery('simple',sqlc.arg(tsquery)) ORDER BY CASE WHEN t.lang::text='en' THEN 0 ELSE 1 END,t.lang LIMIT 1),'[]'::jsonb)::jsonb AS cues,
COALESCE((SELECT c.text FROM video_comments c WHERE c.video_id=v.id AND c.search @@ to_tsquery('simple',sqlc.arg(tsquery)) ORDER BY c.id LIMIT 1),'')::text AS comment_text
FROM videos v WHERE v.id=ANY(sqlc.arg(video_ids)::uuid[]);

-- GetTranscriptCoverage returns the preferred transcript's coverage JSON.
-- SQL NULL means a complete transcript. No row means captions have not started.
-- name: GetTranscriptCoverage :one
SELECT coverage FROM video_transcripts
WHERE video_id = sqlc.arg(video_id)
  AND lang::text NOT LIKE '%-x-ytauto'
ORDER BY CASE WHEN lang::text = 'en' THEN 0 ELSE 1 END, lang
LIMIT 1;
