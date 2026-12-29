-- name: LockArchivedDownloadSpool :one
SELECT dj.spool_dir, v.id AS video_id, v.video_path
FROM download_jobs dj
JOIN videos v ON v.id = dj.video_id
WHERE dj.id = sqlc.arg(id)
  AND dj.kind = 'video' AND NOT dj.refresh AND dj.status = 'succeeded'
  AND dj.spool_dir IS NOT NULL AND dj.finished_at < sqlc.arg(cutoff)
  AND v.media = 'file' AND NOT v.ingest_open AND v.deleted_at IS NULL
  AND v.video_path IS NOT NULL
  AND EXISTS (
    SELECT 1 FROM ingest_jobs ij
    WHERE ij.download_job_id = dj.id AND ij.video_id = v.id
      AND ij.scope_key = '' AND ij.status = 'succeeded' AND ij.finished_at < sqlc.arg(cutoff)
  )
  AND NOT EXISTS (
    SELECT 1 FROM ingest_jobs ij
    WHERE ij.download_job_id = dj.id AND ij.status IN ('queued', 'processing')
  )
FOR UPDATE OF dj SKIP LOCKED
FOR SHARE OF v SKIP LOCKED;
