-- Queries moved out of pkg/archive/ml_jobs.go.
-- The SQL text matches the previous Go statement.

-- source: claimParkedMLJobSQL
-- name: ClaimParkedMLJob :one
UPDATE ml_jobs
SET status = 'processing',
    locked_at = NOW(),
    locked_by = $1,
    lease_token = gen_random_uuid(),
    attempts = CASE WHEN status IN ('queued', 'retry_wait') THEN attempts + 1 ELSE attempts END,
    updated_at = NOW()
WHERE id = (
    SELECT j.id
    FROM ml_jobs j
    LEFT JOIN videos v ON v.id = j.video_id
    WHERE j.kind = ANY($2::text[])
      AND j.status IN ('queued', 'waiting_model', 'waiting_assets', 'retry_wait')
      AND j.retry_at <= now()
    ORDER BY CASE
                 WHEN v.duration_seconds IS NULL OR v.duration_seconds <= 5400 THEN 0
                 WHEN v.duration_seconds <= 14400 THEN 1
                 ELSE 2
             END,
             j.priority,
             CASE WHEN j.priority <= 40 THEN j.updated_at END DESC NULLS LAST,
             j.created_at,
             j.id
    LIMIT 1
    FOR UPDATE OF j SKIP LOCKED
)
RETURNING id::text, lease_token::text, video_id::text, kind, checkpoint::text, attempts;

-- source: parkMLKindSQL
-- name: ParkMLKind :exec
INSERT INTO ml_runtime_health (kind, last_error, retry_at)
VALUES ($1, 'workers-ai', now() + interval '365 days')
ON CONFLICT (kind) DO UPDATE SET
    last_error = EXCLUDED.last_error,
    retry_at = EXCLUDED.retry_at,
    updated_at = now();

-- source: finishMLJobSQL
-- name: FinishMLJob2 :execrows
UPDATE ml_jobs
SET status = $3,
    failure_count = CASE
        WHEN $3::text IN ('failed', 'retry_wait', 'waiting_model', 'waiting_assets') THEN failure_count + 1
        WHEN $3::text IN ('succeeded', 'superseded') THEN 0
        ELSE failure_count
    END,
    last_error = $4,
    locked_at = NULL,
    locked_by = '',
    retry_at = $5,
    updated_at = NOW()
WHERE id = $1
  AND lease_token = $2
  AND status = 'processing';

-- source: releaseDailyLimitSQL
-- name: ReleaseDailyLimit :exec
UPDATE ml_jobs
SET retry_at = now(),
    updated_at = now()
WHERE last_error = 'daily_limit'
  AND status IN ('waiting_model', 'queued', 'retry_wait')
  AND retry_at > now() + interval '15 minutes';

-- source: reapStaleMLJobsSQL
-- name: ReapStaleMLJobs :exec
UPDATE ml_jobs
SET status = 'queued',
    locked_at = NULL,
    locked_by = '',
    updated_at = NOW()
WHERE status = 'processing'
  AND (locked_at IS NULL OR locked_at < NOW() - INTERVAL '15 minutes');

-- source: upsertRuntimeUpSQL
-- name: UpsertRuntimeUp :exec
INSERT INTO ml_runtime_health (kind, failures, last_error, retry_at, verified_at)
VALUES ($1, 0, '', now(), now())
ON CONFLICT (kind) DO UPDATE SET
    last_error = CASE
        WHEN ml_runtime_health.last_error = ''
          OR ml_runtime_health.last_error ILIKE '%runtime is down%'
          OR ml_runtime_health.last_error ILIKE '%health not reported%'
        THEN ''
        ELSE ml_runtime_health.last_error
    END,
    retry_at = CASE
        WHEN ml_runtime_health.last_error = ''
          OR ml_runtime_health.last_error ILIKE '%runtime is down%'
          OR ml_runtime_health.last_error ILIKE '%health not reported%'
        THEN now()
        ELSE ml_runtime_health.retry_at
    END,
    failures = CASE
        WHEN $2::bool
         AND (
            ml_runtime_health.last_error = ''
            OR ml_runtime_health.last_error ILIKE '%runtime is down%'
            OR ml_runtime_health.last_error ILIKE '%health not reported%'
         )
        THEN 0
        ELSE ml_runtime_health.failures
    END,
    down_ticks = 0,
    down_since = NULL,
    verified_at = now(),
    updated_at = now();

-- source: upsertRuntimeDownSQL
-- name: UpsertRuntimeDown :exec
INSERT INTO ml_runtime_health (kind, failures, last_error, retry_at, down_ticks, down_since)
VALUES ($1, $3, $2, now() + interval '1 minute', 1, now())
ON CONFLICT (kind) DO UPDATE SET
    failures = CASE
        WHEN $3 > 0 THEN LEAST(ml_runtime_health.failures + $3, $4)
        ELSE ml_runtime_health.failures
    END,
    down_ticks = LEAST(ml_runtime_health.down_ticks + 1, 2147483647),
    down_since = COALESCE(ml_runtime_health.down_since, now()),
    last_error = EXCLUDED.last_error,
    retry_at = now() + interval '1 minute',
    updated_at = now();

-- source: parkRuntimeJobsSQL
-- name: ParkRuntimeJobs :exec
UPDATE ml_jobs
SET status = 'waiting_model',
    retry_at = greatest(retry_at, now() + interval '1 minute'),
    last_error = $2,
    wait_reason = 'runtime_down',
    parked_by_runtime = $1,
    updated_at = now()
WHERE kind = ANY($3::text[])
  AND status IN ('queued', 'retry_wait', 'waiting_model')
  AND (
      (parked_by_runtime = '' AND wait_reason IN ('', 'backoff', 'vram', 'yield', 'runtime_down'))
      OR (wait_reason = 'runtime_down' AND parked_by_runtime = $1)
  )
  AND (
      parked_by_runtime <> $1
      OR wait_reason <> 'runtime_down'
      OR status <> 'waiting_model'
      OR last_error <> $2
  );

-- source: releaseRuntimeJobsSQL
-- name: ReleaseRuntimeJobs :exec
UPDATE ml_jobs
SET status = 'queued',
    last_error = '',
    wait_reason = '',
    parked_by_runtime = '',
    retry_at = now(),
    updated_at = now()
WHERE kind = ANY($2::text[])
  AND status = 'waiting_model'
  AND (
      parked_by_runtime = $1
      OR (parked_by_runtime = '' AND wait_reason = 'runtime_down'
          AND position($1 || ' runtime is down:' in last_error) > 0)
      OR (parked_by_runtime = '' AND wait_reason = '' AND last_error = ''
          AND EXISTS (SELECT 1 FROM ml_runtime_health h WHERE h.kind = ml_jobs.kind AND h.last_error = ''))
  );

-- source: inline:RecordRuntimeHealthTx
-- name: MlJobsRecordRuntimeHealthTx :one
SELECT down_ticks FROM ml_runtime_health WHERE kind=$1;

-- source: inline:TextclsFailureCount
-- name: MlJobsTextclsFailureCount :one
SELECT failures FROM ml_runtime_health WHERE kind = 'textcls';
