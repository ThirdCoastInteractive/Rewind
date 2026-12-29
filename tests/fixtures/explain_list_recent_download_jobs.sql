EXPLAIN (ANALYZE, BUFFERS, VERBOSE)
WITH top_jobs AS (
      -- The partial created_at index walks newest active jobs and stops after
      -- finding 100 group winners. The NOT EXISTS probe uses the normalized-key
      -- index to reject jobs superseded by a newer row in the same group.
      SELECT dj.id, dj.created_at, dj.kind,
          CASE
              WHEN btrim(dj.url) ~* '^https?://([a-z0-9-]+\.)*(twitter\.com|x\.com)(/|[?#]|$)'
              THEN 'https://x.com' || regexp_replace(
                  split_part(split_part(regexp_replace(btrim(dj.url), '^https?://[^/]+', ''), '?', 1), '#', 1),
                  '/+$', ''
              )
              ELSE btrim(dj.url)
          END AS source_key
      FROM download_jobs dj
      WHERE dj.archived = FALSE
        AND NOT EXISTS (
            SELECT 1
            FROM download_jobs newer
            WHERE newer.archived = FALSE
              AND newer.kind = dj.kind
              AND md5(CASE
                  WHEN btrim(newer.url) ~* '^https?://([a-z0-9-]+\.)*(twitter\.com|x\.com)(/|[?#]|$)'
                  THEN 'https://x.com' || regexp_replace(
                      split_part(split_part(regexp_replace(btrim(newer.url), '^https?://[^/]+', ''), '?', 1), '#', 1),
                      '/+$', ''
                  )
                  ELSE btrim(newer.url)
              END) = md5(CASE
                  WHEN btrim(dj.url) ~* '^https?://([a-z0-9-]+\.)*(twitter\.com|x\.com)(/|[?#]|$)'
                  THEN 'https://x.com' || regexp_replace(
                      split_part(split_part(regexp_replace(btrim(dj.url), '^https?://[^/]+', ''), '?', 1), '#', 1),
                      '/+$', ''
                  )
                  ELSE btrim(dj.url)
              END)
              AND (CASE
                  WHEN btrim(newer.url) ~* '^https?://([a-z0-9-]+\.)*(twitter\.com|x\.com)(/|[?#]|$)'
                  THEN 'https://x.com' || regexp_replace(
                      split_part(split_part(regexp_replace(btrim(newer.url), '^https?://[^/]+', ''), '?', 1), '#', 1),
                      '/+$', ''
                  )
                  ELSE btrim(newer.url)
              END) = (CASE
                  WHEN btrim(dj.url) ~* '^https?://([a-z0-9-]+\.)*(twitter\.com|x\.com)(/|[?#]|$)'
                  THEN 'https://x.com' || regexp_replace(
                      split_part(split_part(regexp_replace(btrim(dj.url), '^https?://[^/]+', ''), '?', 1), '#', 1),
                      '/+$', ''
                  )
                  ELSE btrim(dj.url)
              END)
              AND (newer.created_at, newer.id) > (dj.created_at, dj.id)
        )
      ORDER BY dj.created_at DESC, dj.id DESC
      LIMIT 100
  )
  SELECT dj.id, dj.created_at, dj.updated_at, dj.url, dj.archived_by, dj.status,
      dj.attempts, dj.last_error, dj.started_at, dj.finished_at, dj.spool_dir,
      dj.info_json_path, dj.video_id, dj.refresh, dj.process_pid, dj.archived,
      dj.extra_args, dj.kind, dj.parent_job_id, dj.batch_label, dj.batch_total,
      dj.watch_id, dj.dedupe_key, dj.finish_partial,
      (SELECT count(*)::bigint FROM download_jobs dup
       WHERE dup.archived = FALSE AND dup.kind = top_jobs.kind
         AND md5(CASE
             WHEN btrim(dup.url) ~* '^https?://([a-z0-9-]+\.)*(twitter\.com|x\.com)(/|[?#]|$)'
             THEN 'https://x.com' || regexp_replace(
                 split_part(split_part(regexp_replace(btrim(dup.url), '^https?://[^/]+', ''), '?', 1), '#', 1),
                 '/+$', ''
             )
             ELSE btrim(dup.url)
         END) = md5(top_jobs.source_key)
         AND (CASE
             WHEN btrim(dup.url) ~* '^https?://([a-z0-9-]+\.)*(twitter\.com|x\.com)(/|[?#]|$)'
             THEN 'https://x.com' || regexp_replace(
                 split_part(split_part(regexp_replace(btrim(dup.url), '^https?://[^/]+', ''), '?', 1), '#', 1),
                 '/+$', ''
             )
             ELSE btrim(dup.url)
         END) = top_jobs.source_key) AS duplicate_count
  FROM top_jobs
  JOIN download_jobs dj ON dj.id = top_jobs.id
  ORDER BY dj.created_at DESC, dj.id DESC;
