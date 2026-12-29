-- Queries moved out of internal/db/ingest_source_lookup.go.
-- The SQL text matches the previous Go statement.

-- source: findIngestJobByNormalizedURL
-- name: FindIngestJobByNormalizedURLQuery :one
SELECT ij.id, ij.created_at, ij.updated_at, ij.download_job_id, ij.status, ij.attempts,
       ij.last_error, ij.started_at, ij.finished_at, ij.asset_scope
FROM ingest_jobs ij
JOIN download_jobs dj ON dj.id = ij.download_job_id
WHERE dj.kind = $2
  AND (ij.download_job_id=$3 OR ij.status IN ('queued','processing'))
  AND btrim(COALESCE(ij.asset_scope,''))=''
  AND btrim(COALESCE(dj.info_json_path,''))<>''
  AND btrim(COALESCE(dj.spool_dir,''))<>''
  AND (
    CASE
      WHEN btrim(dj.url) ~* '^https?://([a-z0-9-]+\.)*(twitter\.com|x\.com)(/|[?#]|$)'
      THEN 'https://x.com' || regexp_replace(
        split_part(split_part(regexp_replace(btrim(dj.url), '^https?://[^/]+', ''), '?', 1), '#', 1),
        '/+$',
        ''
      )
      ELSE btrim(dj.url)
    END
  ) = $1
ORDER BY ij.created_at ASC, ij.id ASC
LIMIT 1;
