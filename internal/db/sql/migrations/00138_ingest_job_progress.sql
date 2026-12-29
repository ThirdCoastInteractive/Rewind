-- +goose Up
-- One active ingest per video and scope, plus a heartbeat payload.
ALTER TABLE ingest_jobs
    ADD COLUMN video_id UUID REFERENCES videos(id),
    ADD COLUMN progress JSONB NOT NULL DEFAULT '{}'::jsonb;

ALTER TABLE ingest_jobs
    ADD COLUMN scope_key TEXT GENERATED ALWAYS AS (coalesce(asset_scope, '')) STORED;

UPDATE ingest_jobs ij
SET video_id = dj.video_id
FROM download_jobs dj
WHERE ij.download_job_id = dj.id
  AND ij.video_id IS NULL
  AND dj.video_id IS NOT NULL;

-- Keep the processing row, otherwise the oldest queued row.
WITH ranked AS (
    SELECT id,
           row_number() OVER (
               PARTITION BY video_id, coalesce(asset_scope, '')
               ORDER BY CASE status WHEN 'processing' THEN 0 ELSE 1 END,
                        created_at,
                        id
           ) AS n
    FROM ingest_jobs
    WHERE status IN ('queued', 'processing')
      AND video_id IS NOT NULL
)
UPDATE ingest_jobs ij
SET status = 'failed',
    last_error = 'duplicate active ingest for this video and scope',
    finished_at = COALESCE(ij.finished_at, NOW()),
    updated_at = NOW()
FROM ranked r
WHERE ij.id = r.id
  AND r.n > 1;

CREATE UNIQUE INDEX ingest_jobs_one_active_video_scope
    ON ingest_jobs (video_id, scope_key)
    WHERE status IN ('queued', 'processing')
      AND video_id IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS ingest_jobs_one_active_video_scope;
ALTER TABLE ingest_jobs DROP COLUMN IF EXISTS scope_key;
ALTER TABLE ingest_jobs DROP COLUMN IF EXISTS progress;
ALTER TABLE ingest_jobs DROP COLUMN IF EXISTS video_id;
