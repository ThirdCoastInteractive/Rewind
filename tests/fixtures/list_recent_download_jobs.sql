-- Reproducible, isolated regression fixture for ListRecentDownloadJobs.
-- Run from the repository root with:
--   psql -X -v ON_ERROR_STOP=1 -f tests/fixtures/list_recent_download_jobs.sql
-- The transaction creates only temporary objects and rolls back at the end.
BEGIN;

CREATE TEMP TABLE download_jobs (
    id uuid PRIMARY KEY,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    url text NOT NULL,
    archived_by uuid NOT NULL DEFAULT '00000000-0000-0000-0000-000000000001',
    status text NOT NULL DEFAULT 'queued',
    attempts integer NOT NULL DEFAULT 0,
    last_error text,
    started_at timestamptz,
    finished_at timestamptz,
    spool_dir text,
    info_json_path text,
    video_id uuid,
    refresh boolean NOT NULL DEFAULT false,
    process_pid bigint,
    archived boolean NOT NULL DEFAULT false,
    extra_args text,
    kind text NOT NULL,
    parent_job_id uuid,
    batch_label text,
    batch_total integer,
    watch_id uuid,
    dedupe_key text,
    finish_partial boolean NOT NULL DEFAULT false
);

-- 105 distinct groups with unique timestamps make the 100-row boundary exact.
-- The largest group carries wide payloads to exercise the old full-row sort.
INSERT INTO download_jobs (id, created_at, url, kind, last_error, extra_args)
SELECT ('00000000-0000-0000-0000-' || lpad(i::text, 12, '0'))::uuid,
       timestamptz '2026-01-01 00:00:00+00' + i * interval '1 minute',
       'https://example.test/video/' || i,
       'video',
       CASE WHEN i = 105 THEN repeat('large-error-payload-', 5000) END,
       CASE WHEN i = 105 THEN repeat('large-argument-payload-', 5000) END
FROM generate_series(1, 105) AS i;

-- Three active URL variants normalize to one video group. Equal newest
-- timestamps choose the larger UUID, and the archived fourth row is excluded.
INSERT INTO download_jobs (id, created_at, url, kind, archived, last_error, extra_args) VALUES
 ('00000000-0000-0000-0000-000000009001', '2026-01-03 00:00:00+00', 'https://x.com/fixture/', 'video', false, repeat('wide-', 5000), repeat('args-', 5000)),
 ('00000000-0000-0000-0000-000000009002', '2026-01-03 01:00:00+00', 'https://twitter.com/fixture/?utm=fixture', 'video', false, repeat('wide-', 5000), repeat('args-', 5000)),
 ('00000000-0000-0000-0000-000000009003', '2026-01-03 01:00:00+00', 'https://www.twitter.com/fixture/#fragment', 'video', false, repeat('wide-', 5000), repeat('args-', 5000)),
 ('00000000-0000-0000-0000-000000009004', '2026-01-04 00:00:00+00', 'https://x.com/fixture', 'video', true, 'archived', 'archived'),
 ('00000000-0000-0000-0000-000000009005', '2026-01-03 02:00:00+00', 'https://x.com/fixture', 'playlist', false, 'different kind', 'different kind'),
 ('00000000-0000-0000-0000-000000009006', '2026-01-03 03:00:00+00', ' https://example.com/a/?q=1 ', 'video', false, 'trim only', 'trim only'),
 ('00000000-0000-0000-0000-000000009007', '2026-01-03 04:00:00+00', 'https://example.com/a/', 'video', false, 'distinct generic URL', 'distinct generic URL');

-- Baseline query before the optimization.
CREATE TEMP TABLE baseline_result AS
WITH keyed AS (
    SELECT dj.*,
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
), counted AS (
    SELECT k.*, count(*) OVER (PARTITION BY k.source_key, k.kind)::bigint AS duplicate_count
    FROM keyed k
), picked AS (
    SELECT DISTINCT ON (source_key, kind)
        id, created_at, updated_at, url, archived_by, status, attempts, last_error,
        started_at, finished_at, spool_dir, info_json_path, video_id, refresh,
        process_pid, archived, extra_args, kind, parent_job_id, batch_label,
        batch_total, watch_id, dedupe_key, finish_partial, duplicate_count
    FROM counted
    ORDER BY source_key, kind, created_at DESC, id DESC
)
SELECT * FROM picked ORDER BY created_at DESC LIMIT 100;

-- Candidate query: walk newest active jobs, rejecting rows superseded by a
-- newer row in their normalized URL/kind group, then count only the winners.
CREATE TEMP TABLE candidate_result AS
WITH top_jobs AS (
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

DO $$
BEGIN
    IF EXISTS (
        (SELECT * FROM baseline_result EXCEPT SELECT * FROM candidate_result)
        UNION ALL
        (SELECT * FROM candidate_result EXCEPT SELECT * FROM baseline_result)
    ) THEN
        RAISE EXCEPTION 'baseline and candidate results differ';
    END IF;

    IF (SELECT count(*) FROM candidate_result) <> 100 THEN
        RAISE EXCEPTION 'expected 100 rows, got %', (SELECT count(*) FROM candidate_result);
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM candidate_result
        WHERE id = '00000000-0000-0000-0000-000000009003' AND duplicate_count = 3
    ) THEN
        RAISE EXCEPTION 'normalized URL group winner/count mismatch';
    END IF;
    IF EXISTS (SELECT 1 FROM candidate_result WHERE id = '00000000-0000-0000-0000-000000009004') THEN
        RAISE EXCEPTION 'archived job unexpectedly returned';
    END IF;
    IF NOT EXISTS (SELECT 1 FROM candidate_result WHERE id = '00000000-0000-0000-0000-000000009005') THEN
        RAISE EXCEPTION 'kind-specific group missing';
    END IF;
    IF NOT EXISTS (SELECT 1 FROM candidate_result WHERE id = '00000000-0000-0000-0000-000000009006')
       OR NOT EXISTS (SELECT 1 FROM candidate_result WHERE id = '00000000-0000-0000-0000-000000009007') THEN
        RAISE EXCEPTION 'generic URL normalization changed';
    END IF;
    IF EXISTS (SELECT 1 FROM candidate_result WHERE id = '00000000-0000-0000-0000-000000000001')
       OR NOT EXISTS (SELECT 1 FROM candidate_result WHERE id = '00000000-0000-0000-0000-000000000010') THEN
        RAISE EXCEPTION '100-row boundary mismatch';
    END IF;
END
$$;

SELECT 'baseline/candidate equivalent' AS result,
       (SELECT count(*) FROM candidate_result) AS returned_rows,
       (SELECT duplicate_count FROM candidate_result WHERE id = '00000000-0000-0000-0000-000000009003') AS normalized_group_count,
       (SELECT count(*) FROM download_jobs WHERE archived = FALSE) AS active_fixture_rows;

ROLLBACK;
