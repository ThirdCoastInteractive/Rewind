-- Queries moved out of internal/db/ml_lease.go.
-- The SQL text matches the previous Go statement.

-- source: listProcessingMLLeasesSQL
-- name: ListProcessingMLLeasesQuery :many
SELECT id, video_id, kind, locked_by, locked_at
FROM ml_jobs
WHERE status = 'processing';

-- source: requeueOrphanedMLJobSQL
-- name: RequeueOrphanedMLJob :execrows
UPDATE ml_jobs AS j
SET status = 'queued',
    locked_at = NULL,
    locked_by = '',
    lease_token = NULL,
    last_error = $2,
    updated_at = NOW()
WHERE j.id = $1
  AND j.status = 'processing'
  AND j.locked_by = $3
  AND j.locked_at IS NOT DISTINCT FROM $4
  AND NOT EXISTS (
    SELECT 1 FROM ml_jobs other
    WHERE other.id <> j.id
      AND other.video_id = j.video_id
      AND other.kind = j.kind
      AND other.kind IN ('diarize', 'audio_events')
      AND other.status IN ('queued', 'processing', 'retry_wait', 'waiting_model', 'waiting_assets')
  );

-- source: markLostMLLeaseSQL
-- name: MarkLostMLLeaseQuery :exec
UPDATE ml_jobs
SET last_error = $2,
    updated_at = NOW()
WHERE id = $1
  AND status = 'processing'
  AND locked_by = $3
  AND locked_at IS NOT DISTINCT FROM $4
  AND last_error IS DISTINCT FROM $2;
