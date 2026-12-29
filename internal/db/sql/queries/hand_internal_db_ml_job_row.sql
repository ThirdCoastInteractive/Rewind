-- Queries moved out of internal/db/ml_job_row.go.
-- The SQL text matches the previous Go statement.

-- source: releaseProcessingMLJobsSQL
-- name: ReleaseProcessingMLJobsQuery :exec
UPDATE ml_jobs
SET status='queued', locked_at=NULL, locked_by='', lease_token=NULL, updated_at=NOW()
WHERE status='processing';

-- source: listActiveOpenVideoIDsSQL
-- name: ListActiveOpenVideoIDsQuery :many
SELECT DISTINCT video_id FROM ml_jobs
WHERE priority < 200
  AND status IN ('processing','queued','waiting_model','waiting_assets','retry_wait','paused');

-- source: minOpenPrioritySQL
-- name: MinOpenPriorityQuery :one
SELECT MIN(priority) FROM ml_jobs
WHERE video_id = $1
  AND priority < 200
  AND status IN ('processing','queued','waiting_model','waiting_assets','retry_wait','paused');

-- source: openCardNeededSQL
-- name: OpenCardNeededQuery :one
SELECT EXISTS (
  SELECT 1 FROM ml_jobs j
  WHERE j.priority < 200
    AND (
      (
        j.kind IN ('transcribe', 'diarize')
        AND j.status IN ('queued', 'waiting_model', 'retry_wait')
        AND j.retry_at <= now()
        AND j.last_error LIKE '%free VRAM is below %'
        AND NOT EXISTS (
          SELECT 1 FROM ml_runtime_health h
          WHERE h.kind = j.kind AND h.retry_at > now()
        )
        AND NOT EXISTS (
          SELECT 1 FROM runtime_settings s
          WHERE s.key = 'ml.paused' AND s.value = 'true'::jsonb
        )
        AND (
          SELECT count(*)
          FROM ml_jobs active
          WHERE active.kind = j.kind
            AND active.status = 'processing'
            AND active.locked_at > now() - interval '15 minutes'
        ) < COALESCE((
          SELECT (s.value #>> '{}')::int
          FROM runtime_settings s
          WHERE s.key = 'ml.concurrent'
        ), 2)
      )
      OR (
        j.kind = 'transcribe'
        AND j.status = 'processing'
        AND j.locked_at > now() - interval '15 minutes'
      )
    )
);

-- source: releaseOpenCardWaitsSQL
-- name: ReleaseOpenCardWaitsQuery :exec
UPDATE ml_jobs
SET retry_at = now(), updated_at = now()
WHERE priority < 200
  AND retry_at > now()
  AND last_error LIKE '%free VRAM is below %'
  AND (
    (kind = 'transcribe' AND status IN ('queued', 'waiting_model', 'retry_wait'))
    OR (kind = 'diarize' AND status IN ('queued', 'waiting_model', 'retry_wait'))
  );

-- source: releaseOpenCardHealthSQL
-- name: ReleaseOpenCardHealth :exec
UPDATE ml_runtime_health
SET retry_at = now(), last_error = ''
WHERE kind IN ('transcribe', 'diarize')
  AND retry_at > now()
  AND last_error LIKE '%free VRAM is below %';

-- source: listOpenVideoJobsSQL
-- name: ListOpenVideoJobsQuery :many
WITH open_videos AS MATERIALIZED (
  SELECT DISTINCT video_id FROM ml_jobs
  WHERE priority < 200
    AND status IN ('processing','queued','waiting_model','waiting_assets','retry_wait','paused')
), ranked AS MATERIALIZED (
  SELECT DISTINCT ON (j.video_id, j.kind)
    j.id, j.video_id, j.kind,
    CASE WHEN j.status IN ('processing','queued','waiting_model','waiting_assets','retry_wait','paused') THEN 0 ELSE 1 END AS status_order,
    j.updated_at
  FROM ml_jobs j
  JOIN open_videos o ON o.video_id = j.video_id
  WHERE j.status NOT IN ('cancelled', 'superseded')
  ORDER BY j.video_id, j.kind, status_order, j.updated_at DESC
)
SELECT
  j.id, j.video_id, j.kind, j.status, j.priority, j.transcript_hash, j.model_digest, j.prompt_version,
  j.attempts, j.last_error, j.locked_at, j.locked_by, j.created_at, j.updated_at, j.failure_count,
  j.lease_token, j.retry_at, j.checkpoint, j.range_start, j.range_end, j.retry_instructions,
  j.repair_transcript, j.input_hash,
 CASE WHEN j.status IN ('queued','waiting_model','waiting_assets','retry_wait') THEN COALESCE(NULLIF(rewind_ml_dependency_reason(j.video_id,j.kind,j.input_hash), ''), j.wait_reason) ELSE j.wait_reason END::text AS wait_reason, j.parked_by_runtime,
  j.attempt_cap_count, j.transport_failures, v.title AS video_title, v.duration_seconds, rewind_ml_allowed_actions(j.id, j.video_id, j.kind, j.status)::text[] AS allowed_actions
FROM ranked r
JOIN ml_jobs j ON j.id = r.id
JOIN videos v ON v.id = j.video_id
ORDER BY r.video_id, r.kind, r.status_order, r.updated_at DESC;

-- source: pauseMLJobSQL
-- name: PauseMLJobQuery :execrows
UPDATE ml_jobs
SET status='paused', locked_at=NULL, locked_by='', lease_token=NULL, updated_at=NOW()
WHERE id=$1 AND status<>'processing' AND 'pause'=ANY(rewind_ml_status_actions(status));

-- source: markMLJobPauseSQL
-- name: MarkMLJobPause :execrows
UPDATE ml_jobs
SET last_error='pause requested', updated_at=NOW()
WHERE id=$1 AND status='processing';

-- source: resumeMLJobSQL
-- name: ResumeMLJobQuery :one
SELECT rewind_resume_ml_job_if_available(sqlc.arg(id)::uuid)::bigint AS changed;

-- source: inline:ListParkedMLJobCounts
-- name: MlJobRowListParkedMLJobCounts :many
SELECT parked_by_runtime, count(*)::bigint
FROM ml_jobs
WHERE status = 'waiting_model' AND parked_by_runtime <> ''
GROUP BY parked_by_runtime;

-- source: inline:MLJobLeaseActive
-- name: MlJobRowMLJobLeaseActive :one
SELECT EXISTS (
        SELECT 1 FROM ml_jobs WHERE id=$1 AND lease_token=$2 AND status='processing'
    );
