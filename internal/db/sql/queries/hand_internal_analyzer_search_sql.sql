-- Queries moved out of internal/analyzer/search_sql.go.
-- The SQL text matches the previous Go statement.

-- source: MonthCountSQL
-- name: MonthCount :many
SELECT to_char(upload_date,'YYYY-MM'), format, count(*) FROM videos v WHERE v.id = ANY($1::uuid[]) AND v.channel_row_id = ANY($2::uuid[]) GROUP BY 1, 2;

-- source: cueSQL
-- name: Cue :many
SELECT t.video_id, t.cues
FROM video_transcripts t
JOIN videos v ON v.id = t.video_id
WHERE t.video_id = ANY($1::uuid[])
  AND v.channel_row_id = ANY($2::uuid[])
ORDER BY t.video_id, CASE WHEN t.lang::text = 'en' THEN 0 ELSE 1 END, t.lang::text;

-- source: textSQL
-- name: Text :many
SELECT v.id, v.description, v.tags
FROM videos v
WHERE v.id = ANY($1::uuid[])
  AND v.channel_row_id = ANY($2::uuid[]);

-- source: analyzerSearchSQL
-- sqlc's compiler does not export RETURNS TABLE columns from this plpgsql
-- function. row_to_json keeps the same function call and the same columns.
-- name: AnalyzerSearch :many
SELECT
  (j->>'id')::uuid AS id,
  (j->>'title')::text AS title,
  (j->>'format')::text AS format,
  (j->>'media')::text AS media,
  (j->>'src')::text AS src,
  CASE WHEN j->>'upload_date' IS NULL THEN NULL ELSE (j->>'upload_date')::date END AS upload_date,
  (j->>'scope')::text AS scope
FROM (
  SELECT row_to_json(s) AS j
  FROM analyzer_search(
    sqlc.arg(channel_ids)::uuid[],
    sqlc.arg(groups)::int[],
    sqlc.arg(scopes)::text[],
    sqlc.arg(queries)::text[],
    sqlc.arg(excludes)::bool[],
    sqlc.narg(from_date)::date,
    sqlc.narg(to_date)::date,
    sqlc.arg(formats)::text[],
    sqlc.arg(availability)::text[]
  ) s
) rows;
