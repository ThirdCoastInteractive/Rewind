-- +goose Up
CREATE INDEX IF NOT EXISTS ingest_jobs_parent_history ON ingest_jobs (download_job_id, created_at DESC, id DESC);

-- These succeeded rows only own asset-worker history; they never downloaded
-- media. Give them their own type so URL grouping cannot hide a real capture.
UPDATE download_jobs dj SET kind='assets'
WHERE dj.kind='video' AND dj.refresh AND dj.attempts=0
  AND dj.started_at IS NULL AND dj.finished_at IS NULL
  AND dj.video_id IS NOT NULL
  AND btrim(COALESCE(dj.spool_dir,''))=''
  AND btrim(COALESCE(dj.info_json_path,''))=''
  AND EXISTS (SELECT 1 FROM ingest_jobs ij WHERE ij.download_job_id=dj.id);

-- +goose Down
UPDATE download_jobs SET kind='video' WHERE kind='assets';
DROP INDEX IF EXISTS ingest_jobs_parent_history;
