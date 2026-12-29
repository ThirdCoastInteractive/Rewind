-- EnqueueMLJob inserts a queued ML job. Any unique conflict is a benign duplicate.
-- name: EnqueueMLJob :exec
INSERT INTO ml_jobs (
    video_id,
    kind,
    status,
    priority,
    transcript_hash,
    model_digest,
    prompt_version,
    input_hash
)
SELECT
    sqlc.arg(video_id), sqlc.arg(kind), 'queued', sqlc.arg(priority),
    sqlc.arg(transcript_hash), sqlc.arg(model_digest), sqlc.arg(prompt_version), sqlc.arg(input_hash)
WHERE NOT EXISTS (
    SELECT 1 FROM ml_jobs stopped
    WHERE stopped.video_id=sqlc.arg(video_id) AND stopped.kind=sqlc.arg(kind)
      AND stopped.status IN ('cancelled','paused')
      AND stopped.prompt_version=sqlc.arg(prompt_version)
      AND (
        (sqlc.arg(kind)::text IN ('diarize','audio_events') AND split_part(stopped.input_hash,':',1)=split_part(sqlc.arg(input_hash)::text,':',1))
        OR (sqlc.arg(kind)::text NOT IN ('diarize','audio_events') AND stopped.transcript_hash=sqlc.arg(transcript_hash))
      )
)
ON CONFLICT DO NOTHING;

-- RequeueMLJob flips a terminal row with the same uniqueness key back to queued.
-- A competing active follow-on makes this a benign no-op.
-- name: RequeueMLJob :exec
SELECT rewind_requeue_ml_job_if_available(
    sqlc.arg(video_id), sqlc.arg(kind), sqlc.arg(transcript_hash),
    sqlc.arg(model_digest), sqlc.arg(prompt_version), sqlc.arg(input_hash)
);

-- PromoteMLJobByKey lowers priority on an existing claimable row matching the
-- uniqueness key so explicit user requests never remain parked in the sweep band.
-- name: PromoteMLJobByKey :exec
UPDATE ml_jobs
SET priority = LEAST(priority, sqlc.arg(priority)),
    retry_at = LEAST(retry_at, now()),
    updated_at = now()
WHERE video_id = sqlc.arg(video_id)
  AND kind = sqlc.arg(kind)
  AND transcript_hash = sqlc.arg(transcript_hash)
  AND model_digest = sqlc.arg(model_digest)
  AND prompt_version = sqlc.arg(prompt_version)
  AND input_hash = sqlc.arg(input_hash)
  AND status IN ('queued', 'retry_wait', 'waiting_model', 'waiting_assets')
  AND priority > sqlc.arg(priority);

-- ClaimMLJob takes one queued (or cooled-down waiting_model) row of the
-- requested kinds. Parallel claims of one kind must target different videos.
-- waiting_model / waiting_assets reclaims do not increment attempts.
-- failure_count counts those waits; attempts still do not.
-- Equal-priority fresh files are newest-first; background work drains oldest-first.
-- Interactive priority <=40 work can preempt started background transcriptions.
-- Otherwise started transcriptions sort ahead of new background jobs. Background priority >=200
-- receives an aging tier after 30 minutes, followed by priority, duration lane,
-- progress, fresh updated_at, and created_at.
-- FOR UPDATE OF j SKIP LOCKED so the videos join does not lock video rows.
-- name: ClaimMLJob :one
WITH exhausted AS (
    UPDATE ml_jobs
    SET status = 'failed',
        last_error = CASE WHEN btrim(COALESCE(last_error,'')) = '' THEN 'attempt cap reached before claim' ELSE last_error || '; attempt cap reached before claim' END,
        locked_at = NULL, locked_by = '', updated_at = NOW()
    WHERE id IN (
      SELECT id FROM ml_jobs
      WHERE voice_campaign_target_id IS NULL
        AND status IN ('queued', 'waiting_model', 'waiting_assets', 'retry_wait')
        AND attempt_cap_count >= GREATEST(COALESCE(NULLIF(sqlc.arg(max_attempts)::int, 0), 50), 1)
      ORDER BY updated_at, id LIMIT 100 FOR UPDATE SKIP LOCKED
    )
    RETURNING id AS exhausted_id
)
UPDATE ml_jobs AS target
SET status = 'processing',
    locked_at = NOW(),
    locked_by = sqlc.arg(worker_id),
    lease_token = gen_random_uuid(),
    attempts = CASE WHEN status IN ('queued', 'retry_wait') THEN attempts + 1 ELSE attempts END,
    attempt_cap_count = attempt_cap_count + 1,
    updated_at = NOW()
WHERE id = (
    SELECT j.id
    FROM ml_jobs j
    LEFT JOIN videos v ON v.id = j.video_id
    WHERE j.voice_campaign_target_id IS NULL
      AND rewind_ml_dependencies_ready(j.video_id, j.kind, j.input_hash)
      AND NOT EXISTS (
          SELECT 1 FROM runtime_settings s
          WHERE s.key = 'ml.paused' AND s.value = 'true'::jsonb
      )
      AND j.kind = ANY(sqlc.arg(kinds)::text[])
      AND NOT EXISTS (
          SELECT 1 FROM ml_jobs sibling
          WHERE sibling.video_id = j.video_id AND sibling.kind = j.kind AND sibling.status = 'processing'
      )
      AND j.status IN ('queued', 'waiting_model', 'waiting_assets', 'retry_wait')
      AND j.attempt_cap_count < GREATEST(COALESCE(NULLIF(sqlc.arg(max_attempts)::int, 0), 50), 1)
      AND j.retry_at <= now()
      AND NOT EXISTS (SELECT 1 FROM ml_runtime_health h WHERE h.kind=j.kind AND h.retry_at>now())
      AND (
          j.status = 'queued'
          OR j.retry_at <= now()
      )
      AND (
          SELECT count(*)
          FROM ml_jobs active
          WHERE active.status = 'processing'
            AND active.kind = j.kind
            AND active.locked_at > NOW() - INTERVAL '15 minutes'
      ) < sqlc.arg(slot_limit)::int
      AND (sqlc.arg(max_priority)::int = 0 OR j.priority < sqlc.arg(max_priority)::int)
    ORDER BY CASE WHEN j.priority <= 40 THEN 0 ELSE 1 END,
             CASE WHEN j.priority <= 40 THEN j.priority ELSE 0 END,
             CASE
                 WHEN j.kind = 'transcribe'
                  AND jsonb_typeof(j.checkpoint) = 'object'
                  AND jsonb_typeof(j.checkpoint->'slice_end') = 'number'
                  AND (j.checkpoint->>'slice_end') ~ '^[0-9]{1,15}(\.[0-9]+)?$'
                 THEN 0 ELSE 1
             END,
             CASE WHEN j.priority >= 200 AND j.created_at <= NOW() - INTERVAL '30 minutes' THEN 0 ELSE 1 END,
             j.priority,
             CASE
                 WHEN v.duration_seconds IS NULL OR v.duration_seconds <= 5400 THEN 0
                 WHEN v.duration_seconds <= 14400 THEN 1
                 ELSE 2
             END,
             CASE
                 WHEN j.kind = 'transcribe'
                  AND jsonb_typeof(j.checkpoint) = 'object'
                  AND jsonb_typeof(j.checkpoint->'slice_end') = 'number'
                  AND (j.checkpoint->>'slice_end') ~ '^[0-9]{1,15}(\.[0-9]+)?$'
                 THEN COALESCE((j.checkpoint->>'slice_end')::double precision, 0)
                 ELSE 0
             END DESC,
             CASE WHEN j.kind <> 'transcribe' AND j.priority <= 40 THEN j.updated_at END DESC NULLS LAST,
             j.created_at,
             j.id
    LIMIT 1
    FOR UPDATE OF j SKIP LOCKED
)
RETURNING *;

-- ClaimMLJobByID claims only an operator-selected job. It intentionally bypasses
-- the global ml.paused setting and normal queue ordering, while preserving the
-- same processing lease fields used by background workers.
-- name: ClaimMLJobByID :one
WITH exhausted AS (
    UPDATE ml_jobs
    SET status = 'failed',
        last_error = CASE WHEN btrim(COALESCE(last_error,'')) = '' THEN 'attempt cap reached before claim' ELSE last_error || '; attempt cap reached before claim' END,
        locked_at = NULL, locked_by = '', updated_at = NOW()
    WHERE id = sqlc.arg(id)
      AND voice_campaign_target_id IS NULL
      AND status IN ('queued', 'paused', 'waiting_model', 'waiting_assets', 'retry_wait')
      AND attempt_cap_count >= GREATEST(COALESCE(NULLIF(sqlc.arg(max_attempts)::int, 0), 50), 1)
    RETURNING id AS exhausted_id
)
UPDATE ml_jobs AS target
SET status = 'processing',
    locked_at = NOW(),
    locked_by = sqlc.arg(worker_id),
    lease_token = gen_random_uuid(),
    attempts = attempts + 1,
    attempt_cap_count = attempt_cap_count + 1,
    updated_at = NOW()
WHERE target.id = sqlc.arg(id)
  AND target.voice_campaign_target_id IS NULL
  AND rewind_ml_dependencies_ready(target.video_id, target.kind, target.input_hash)
  AND target.status IN ('queued', 'paused', 'waiting_model', 'waiting_assets', 'retry_wait')
  AND target.attempt_cap_count < GREATEST(COALESCE(NULLIF(sqlc.arg(max_attempts)::int, 0), 50), 1)
RETURNING *;

-- FinishMLJob records a terminal or waiting_model status and releases the lock.
-- name: FinishMLJob :exec
UPDATE ml_jobs
SET status = sqlc.arg(status),
    failure_count = CASE
        WHEN sqlc.arg(status)::text IN ('failed', 'retry_wait', 'waiting_model', 'waiting_assets') THEN failure_count + 1
        WHEN sqlc.arg(status)::text IN ('succeeded', 'superseded') THEN 0
        ELSE failure_count
    END,
    attempt_cap_count = CASE
        WHEN sqlc.arg(status)::text = 'queued'
         AND (
            sqlc.arg(last_error)::text = ''
            OR sqlc.arg(last_error)::text LIKE 'yielded to %'
            OR sqlc.arg(last_error)::text ILIKE '%free VRAM is below %'
            OR sqlc.arg(last_error)::text ILIKE '%waiting_capacity%'
         )
        THEN GREATEST(attempt_cap_count - 1, 0)
        ELSE attempt_cap_count
    END,
    transport_failures = CASE
        WHEN sqlc.arg(status)::text IN ('succeeded', 'superseded') THEN 0
        ELSE transport_failures
    END,
    wait_reason = CASE
        WHEN sqlc.arg(status)::text = 'waiting_assets' THEN 'assets'
        WHEN sqlc.arg(last_error)::text ILIKE '%free VRAM is below %' THEN 'vram'
        WHEN sqlc.arg(last_error)::text ILIKE '%waiting_capacity%' THEN 'capacity'
        WHEN sqlc.arg(last_error)::text ILIKE '%yielded%' THEN 'yield'
        WHEN sqlc.arg(status)::text = 'retry_wait' THEN 'backoff'
        WHEN sqlc.arg(status)::text = 'waiting_model' AND sqlc.arg(last_error)::text ILIKE '%runtime is down%' THEN 'runtime_down'
        WHEN sqlc.arg(status)::text = 'waiting_model' THEN 'backoff'
        ELSE ''
    END,
    last_error = sqlc.arg(last_error),
    model_digest = COALESCE(NULLIF(sqlc.arg(model_digest), ''), model_digest),
    prompt_version = COALESCE(NULLIF(sqlc.arg(prompt_version), ''), prompt_version),
    locked_at = NULL,
    locked_by = '',
    retry_at = now() + make_interval(secs => sqlc.arg(retry_seconds)::int),
    updated_at = NOW()
WHERE id = sqlc.arg(id) AND lease_token = sqlc.arg(lease_token) AND status='processing';

-- name: RecordMLJobTransportFailure :one
UPDATE ml_jobs
SET transport_failures = transport_failures + 1
WHERE id = sqlc.arg(id) AND lease_token = sqlc.arg(lease_token) AND status = 'processing'
RETURNING transport_failures;

-- name: ResetMLJobTransportFailures :exec
UPDATE ml_jobs
SET transport_failures = 0
WHERE id = sqlc.arg(id) AND lease_token = sqlc.arg(lease_token) AND status = 'processing';

-- HeartbeatMLJob refreshes the serial-GPU lock so RecoverStuckMLJobs ignores
-- a long whisper/ollama run.
-- name: HeartbeatMLJob :execrows
UPDATE ml_jobs
SET locked_at = NOW(),
    updated_at = NOW()
WHERE id = sqlc.arg(id)
  AND lease_token = sqlc.arg(lease_token)
  AND status = 'processing';

-- UpdateMLJobProgress stores operator-visible progress and refreshes the lease.
-- name: UpdateMLJobProgress :execrows
UPDATE ml_jobs
SET checkpoint = sqlc.arg(checkpoint),
    locked_at = NOW(),
    updated_at = NOW()
WHERE id = sqlc.arg(id)
  AND lease_token = sqlc.arg(lease_token)
  AND status = 'processing';

-- RecoverStuckMLJobs requeues processing rows whose lock is older than 15m.
-- name: RecoverStuckMLJobs :exec
UPDATE ml_jobs
SET status = 'queued',
    locked_at = NULL,
    locked_by = '',
    updated_at = NOW()
WHERE status = 'processing'
  AND (locked_at IS NULL OR locked_at < NOW() - INTERVAL '15 minutes');

-- GetMLJob returns one job by id.
-- name: GetMLJob :one
SELECT * FROM ml_jobs WHERE id = sqlc.arg(id);

-- ListMLJobsForVideo lists jobs for a video, newest first.
-- name: ListMLJobsForVideo :many
SELECT * FROM ml_jobs
WHERE video_id = sqlc.arg(video_id)
ORDER BY created_at DESC;

-- name: RequestVideoContextAfterCaptions :exec
INSERT INTO requested_video_context (video_id)
SELECT v.id FROM videos v
WHERE v.id = sqlc.arg(video_id)
  AND NOT COALESCE((SELECT t.analysis_ready FROM video_transcripts t WHERE t.video_id = v.id
      ORDER BY CASE WHEN t.lang::text = 'en' THEN 0 ELSE 1 END, t.lang LIMIT 1), false)
ON CONFLICT (video_id) DO NOTHING;

-- name: HasRequestedVideoContext :one
SELECT EXISTS (SELECT 1 FROM requested_video_context WHERE video_id = sqlc.arg(video_id));

-- ReconcileRequestedVideoContext hands off explicit work even when no archive
-- sweep runs. Consume the request and queue its current transcript atomically.
-- name: ReconcileRequestedVideoContext :exec
WITH ready AS MATERIALIZED (
    SELECT r.video_id
    FROM requested_video_context r
    JOIN LATERAL (
        SELECT t.analysis_ready, t.text FROM video_transcripts t WHERE t.video_id = r.video_id
        ORDER BY CASE WHEN t.lang::text = 'en' THEN 0 ELSE 1 END, t.lang LIMIT 1
    ) t ON t.analysis_ready AND btrim(t.text) <> ''
    JOIN videos v ON v.id = r.video_id AND NOT v.ingest_open
    WHERE NOT EXISTS (SELECT 1 FROM runtime_settings WHERE key = 'ml.paused' AND value = 'true'::jsonb)
    ORDER BY r.requested_at, r.video_id
    LIMIT 100 FOR UPDATE OF r SKIP LOCKED
), consumed AS (
    DELETE FROM requested_video_context r USING ready
    WHERE r.video_id = ready.video_id
    RETURNING r.video_id, r.requested_at, transcript_fingerprint(r.video_id)::text AS transcript_hash
)
INSERT INTO ml_jobs(video_id, kind, priority, transcript_hash, model_digest, prompt_version)
SELECT c.video_id, 'context_windows', 100, c.transcript_hash, '', sqlc.arg(prompt_version)
FROM consumed c
WHERE NOT EXISTS (
    SELECT 1 FROM ml_jobs j WHERE j.video_id = c.video_id AND j.kind = 'context_windows'
      AND j.transcript_hash = c.transcript_hash AND j.prompt_version = sqlc.arg(prompt_version)
      AND (j.status IN ('queued', 'processing', 'waiting_model', 'waiting_assets', 'retry_wait', 'paused', 'succeeded')
           OR (j.status = 'cancelled' AND j.updated_at >= c.requested_at))
)
AND NOT EXISTS (
    SELECT 1 FROM context_window_sets s WHERE s.video_id = c.video_id
      AND s.transcript_hash = c.transcript_hash AND s.status = 'succeeded'
      AND (s.prompt_version = sqlc.arg(prompt_version) OR s.prompt_version LIKE sqlc.arg(prompt_version) || ':retry:%')
)
ON CONFLICT DO NOTHING;

-- name: ListVideoProcessingJobs :many
SELECT sqlc.embed(j), CASE WHEN j.status IN ('queued','waiting_model','waiting_assets','retry_wait')
    THEN COALESCE(NULLIF(rewind_ml_dependency_reason(j.video_id,j.kind,j.input_hash), ''), j.wait_reason)
    ELSE j.wait_reason END::text AS current_wait_reason, rewind_ml_allowed_actions(j.id, j.video_id, j.kind, j.status)::text[] AS allowed_actions
FROM ml_jobs j WHERE j.video_id=sqlc.arg(video_id) ORDER BY j.created_at DESC;

-- name: ListRecentMLJobs :many
WITH ranked AS MATERIALIZED (
  SELECT
    j.id,
    CASE j.status
      WHEN 'processing' THEN 0
      WHEN 'queued' THEN 1
      WHEN 'retry_wait' THEN 2
      WHEN 'waiting_model' THEN 3
      WHEN 'waiting_assets' THEN 4
      WHEN 'paused' THEN 5
      ELSE 6
    END AS status_order,
    CASE
      WHEN v.duration_seconds IS NULL OR v.duration_seconds <= 5400 THEN 0
      WHEN v.duration_seconds <= 14400 THEN 1
      ELSE 2
    END AS duration_order,
    j.priority,
    CASE WHEN j.priority <= 40 THEN j.updated_at END AS fresh_updated_at,
    j.created_at
  FROM ml_jobs j
  JOIN videos v ON v.id = j.video_id
  WHERE j.status <> 'cancelled'
  ORDER BY
    status_order,
    duration_order,
    j.priority,
    fresh_updated_at DESC NULLS LAST,
    j.created_at,
    j.id
  LIMIT 100
)
SELECT j.id, j.video_id, j.kind, j.status, j.priority, j.transcript_hash, j.model_digest, j.prompt_version, j.attempts, j.last_error, j.locked_at, j.locked_by, j.created_at, j.updated_at, j.failure_count, j.lease_token, j.retry_at, j.checkpoint, j.range_start, j.range_end, j.retry_instructions, j.repair_transcript, j.input_hash, CASE WHEN j.status IN ('queued','waiting_model','waiting_assets','retry_wait') THEN COALESCE(NULLIF(rewind_ml_dependency_reason(j.video_id,j.kind,j.input_hash), ''), j.wait_reason) ELSE j.wait_reason END::text AS wait_reason, j.parked_by_runtime, j.attempt_cap_count, j.transport_failures, v.title AS video_title, v.duration_seconds, rewind_ml_allowed_actions(j.id, j.video_id, j.kind, j.status)::text[] AS allowed_actions
FROM ranked r
JOIN ml_jobs j ON j.id = r.id
JOIN videos v ON v.id = j.video_id
ORDER BY r.status_order, r.duration_order, r.priority, r.fresh_updated_at DESC NULLS LAST, r.created_at, r.id;

-- name: CountMLJobs :many
SELECT kind, status, count(*)::bigint AS n
FROM ml_jobs
GROUP BY kind, status
ORDER BY kind, status;

-- name: ListMLQueue :many
SELECT j.id, j.video_id, j.kind, j.status, j.priority, j.transcript_hash, j.model_digest, j.prompt_version, j.attempts, j.last_error, j.locked_at, j.locked_by, j.created_at, j.updated_at, j.failure_count, j.lease_token, j.retry_at, j.checkpoint, j.range_start, j.range_end, j.retry_instructions, j.repair_transcript, j.input_hash, CASE WHEN j.status IN ('queued','waiting_model','waiting_assets','retry_wait') THEN COALESCE(NULLIF(rewind_ml_dependency_reason(j.video_id,j.kind,j.input_hash), ''), j.wait_reason) ELSE j.wait_reason END::text AS wait_reason, j.parked_by_runtime, j.attempt_cap_count, j.transport_failures, v.title AS video_title, rewind_ml_allowed_actions(j.id, j.video_id, j.kind, j.status)::text[] AS allowed_actions
FROM ml_jobs j JOIN videos v ON v.id = j.video_id
WHERE (sqlc.arg(kind) = '' OR j.kind = sqlc.arg(kind))
  AND (sqlc.arg(status) = '' OR j.status = sqlc.arg(status))
ORDER BY
  CASE j.status
    WHEN 'processing' THEN 0
    WHEN 'queued' THEN 1
    WHEN 'retry_wait' THEN 2
    WHEN 'waiting_model' THEN 3
    WHEN 'waiting_assets' THEN 4
    ELSE 5
  END,
  j.priority,
  CASE WHEN j.priority <= 40 THEN j.updated_at END DESC NULLS LAST,
  j.created_at,
  j.id
LIMIT sqlc.arg(row_limit);

-- name: GetMLJobByKey :one
SELECT * FROM ml_jobs
WHERE video_id = sqlc.arg(video_id)
  AND kind = sqlc.arg(kind)
  AND transcript_hash = sqlc.arg(transcript_hash)
ORDER BY updated_at DESC
LIMIT 1;

-- name: ListenMLJobs :exec
LISTEN ml_jobs;

-- HasQueuedLiveSlice lets the downloader bound the queue even when the
-- worker promotes all pending jobs for one video to the same priority.
-- name: HasQueuedLiveSlice :one
SELECT EXISTS (
    SELECT 1 FROM ml_jobs
    WHERE video_id = sqlc.arg(video_id) AND kind = 'transcribe'
      AND status = 'queued' AND transcript_hash LIKE 'live:%'
)::boolean;

-- PromoteArchivedVideoJobs moves every claimable job for a video whose file
-- just landed to the fresh band. A hotter priority is left alone. updated_at
-- is now so this video is claimed before older fresh work.
-- name: PromoteArchivedVideoJobs :exec
UPDATE ml_jobs
SET priority = LEAST(priority, sqlc.arg(priority)),
    updated_at = now()
WHERE video_id = sqlc.arg(video_id)
  AND status IN ('queued', 'retry_wait', 'waiting_model', 'waiting_assets')
  AND priority > sqlc.arg(priority);

-- PromoteRecentArchiveJobs pulls sweep work (priority >= 200) for a newly
-- archived file into the fresh band. Jobs already in that band are not
-- touched, so a minute tick does not reshuffle them. updated_at matches the
-- video's other fresh jobs, or the file's created_at, so a later publish
-- stays at the front. priority is plugin.PriorityFresh.
-- name: PromoteRecentArchiveJobs :exec
UPDATE ml_jobs j
SET priority = LEAST(j.priority, sqlc.arg(priority)),
    updated_at = COALESCE(
        (
            SELECT MAX(fresh.updated_at)
            FROM ml_jobs fresh
            WHERE fresh.video_id = j.video_id
              AND fresh.priority <= sqlc.arg(priority)
              AND fresh.id <> j.id
        ),
        v.created_at
    )
FROM videos v
WHERE j.video_id = v.id
  AND v.media = 'file'
  AND COALESCE(btrim(v.video_path), '') <> ''
  AND j.status IN ('queued', 'retry_wait', 'waiting_model', 'waiting_assets')
  AND j.priority >= 200
  AND j.priority > sqlc.arg(priority)
  AND (
    v.created_at > now() - interval '24 hours'
    OR EXISTS (
        SELECT 1
        FROM ml_jobs fresh
        WHERE fresh.video_id = v.id
          AND fresh.priority <= sqlc.arg(priority)
          AND fresh.updated_at > now() - interval '24 hours'
    )
  );

-- VideoClaimsFreshQueue reports whether follow-on work for this video belongs
-- at the front of the queue.
-- name: VideoClaimsFreshQueue :one
SELECT EXISTS (
    SELECT 1
    FROM videos v
    WHERE v.id = sqlc.arg(video_id)
      AND v.media = 'file'
      AND COALESCE(btrim(v.video_path), '') <> ''
      AND (
        v.created_at > now() - interval '24 hours'
        OR EXISTS (
            SELECT 1
            FROM ml_jobs j
            WHERE j.video_id = v.id
              AND j.priority <= 40
              AND j.updated_at > now() - interval '24 hours'
        )
      )
) AS claims_fresh;

-- PromoteContextJobs raises context priority without changing retry state.
-- name: PromoteContextJobs :exec
UPDATE ml_jobs
SET priority = LEAST(priority, 100),
    updated_at = now()
WHERE video_id = sqlc.arg(video_id) AND transcript_hash = sqlc.arg(transcript_hash)
  AND kind = 'context_windows' AND status IN ('queued', 'retry_wait', 'waiting_model', 'waiting_assets');

-- SupersedeStaleContextJobs drops queued demand rows whose transcript fingerprint
-- is no longer current so they cannot run ahead of the live hash.
-- name: SupersedeStaleContextJobs :exec
UPDATE ml_jobs
SET status = 'superseded',
    last_error = 'transcript fingerprint changed',
    locked_at = NULL,
    locked_by = '',
    updated_at = now()
WHERE video_id = sqlc.arg(video_id)
  AND kind = 'context_windows'
  AND NOT (input_hash LIKE 'live-context:%' AND EXISTS (
      SELECT 1 FROM videos v WHERE v.id=ml_jobs.video_id AND v.ingest_open))
  AND (
    transcript_hash <> sqlc.arg(transcript_hash)
    OR (sqlc.arg(input_hash) <> '' AND input_hash <> sqlc.arg(input_hash))
  )
  AND status IN ('queued', 'retry_wait', 'waiting_model', 'waiting_assets');

-- ListQueuedContextHolds returns context jobs still waiting on a prerequisite.
-- name: ListQueuedContextHolds :many
SELECT j.id, j.video_id, j.input_hash,
       rewind_ml_dependency_reason(j.video_id, j.kind, j.input_hash)::text AS wait_reason
FROM ml_jobs j
WHERE j.kind = 'context_windows'
  AND NOT EXISTS (SELECT 1 FROM videos v WHERE v.id=j.video_id AND v.ingest_open)
  AND j.status IN ('queued', 'retry_wait', 'waiting_model', 'waiting_assets', 'paused')
  AND rewind_ml_dependency_reason(j.video_id, j.kind, j.input_hash) <> '';

-- name: GetTranscriptFingerprint :one
SELECT transcript_fingerprint(sqlc.arg(video_id)::uuid)::text AS fingerprint;

-- HasContextDemand avoids scheduling enriched regeneration for untouched archive rows.
-- name: HasContextDemand :one
SELECT EXISTS (
    SELECT 1 FROM ml_jobs j
    WHERE j.video_id=sqlc.arg(video_id)
      AND j.kind='context_windows'
      AND (
          j.status='processing'
          OR (j.status IN ('queued','retry_wait') AND j.retry_at<=now()
              AND NOT EXISTS (SELECT 1 FROM ml_runtime_health h WHERE h.kind=j.kind AND h.retry_at>now()))
      )
    UNION ALL SELECT 1 FROM clips c WHERE c.video_id=sqlc.arg(video_id) AND c.updated_at>now()-interval '24 hours'
    UNION ALL SELECT 1 FROM playback_positions p WHERE p.video_id=sqlc.arg(video_id) AND p.updated_at>now()-interval '24 hours'
    UNION ALL SELECT 1 FROM videos v WHERE v.id=sqlc.arg(video_id) AND v.media='file' AND v.created_at>now()-interval '7 days'
)::boolean;

-- name: LockMLPublication :one
SELECT id FROM ml_jobs WHERE id=sqlc.arg(id) AND lease_token=sqlc.arg(lease_token) AND status='processing' FOR UPDATE;

-- name: GetContextChunk :one
SELECT output FROM context_window_chunks WHERE set_id=sqlc.arg(set_id) AND ordinal=sqlc.arg(ordinal);

-- name: SaveContextChunk :exec
INSERT INTO context_window_chunks(set_id,ordinal,output) VALUES(sqlc.arg(set_id),sqlc.arg(ordinal),sqlc.arg(output)) ON CONFLICT DO NOTHING;

-- name: LockVideoForContext :one
SELECT id FROM videos WHERE id=sqlc.arg(id) FOR UPDATE;

-- name: LockTranscriptForContext :exec
SELECT video_id FROM video_transcripts WHERE video_id=sqlc.arg(video_id) FOR UPDATE;

-- name: HasHigherPriorityMLJob :one
SELECT EXISTS(
    SELECT 1 FROM ml_jobs j
    WHERE j.kind = ANY(sqlc.arg(kinds)::text[])
      AND j.status IN ('queued','retry_wait')
      AND j.retry_at <= now()
      AND j.priority < sqlc.arg(priority)
      AND NOT EXISTS (SELECT 1 FROM ml_runtime_health h WHERE h.kind=j.kind AND h.retry_at>now())
)::boolean;

-- HasProcessingMLJob is a live peer of another GPU kind. A processing row is
-- either using the GPU or blocked on admission. A checkpoint yield lets it run.
-- The 15 minute lock window matches RecoverStuckMLJobs, so a dead worker's
-- lease does not count as a peer.
-- name: HasProcessingMLJob :one
SELECT EXISTS(
    SELECT 1 FROM ml_jobs j
    WHERE j.kind = ANY(sqlc.arg(kinds)::text[])
      AND j.status = 'processing'
      AND j.locked_at > now() - interval '15 minutes'
)::boolean;

-- CooldownMLKind parks every claimable row of a kind briefly so ClaimMLJob will
-- not hot-loop until ml_runtime_health.retry_at expires.
-- queued/retry_wait become waiting_model; attempts are not touched.
-- name: CooldownMLKind :exec
UPDATE ml_jobs
SET retry_at = greatest(retry_at, now() + interval '2 minutes'),
    status = CASE WHEN status IN ('queued', 'retry_wait') THEN 'waiting_model' ELSE status END
WHERE kind = sqlc.arg(kind)
  AND status IN ('queued', 'retry_wait', 'waiting_model');

-- RecordMLRuntimeFailure cools the kind briefly. First insert used to
-- default retry_at=now(), so ClaimMLJob reclaimed transcribe every minute.
-- name: RecordMLRuntimeFailure :exec
INSERT INTO ml_runtime_health(kind, failures, last_error, retry_at)
VALUES (sqlc.arg(kind), 1, sqlc.arg(last_error), now() + interval '2 minutes')
ON CONFLICT (kind) DO UPDATE SET
    failures = ml_runtime_health.failures + 1,
    last_error = EXCLUDED.last_error,
    retry_at = now() + interval '2 minutes',
    updated_at = now();

-- name: RecordMLRuntimeSuccess :exec
INSERT INTO ml_runtime_health(kind,verified_at) VALUES(sqlc.arg(kind),now())
ON CONFLICT(kind) DO UPDATE SET failures=0,last_error='',retry_at=now(),verified_at=now(),updated_at=now();

-- EnqueueDemandContextJobs queues context for recent clip/playback activity and
-- files archived in the last week. Catalog-only rows are skipped.
-- A long file is skipped until captions cover it. A partial transcript must
-- not grow a new context row every time the fingerprint moves.
-- name: EnqueueDemandContextJobs :exec
INSERT INTO ml_jobs(video_id,kind,priority,transcript_hash,model_digest,prompt_version)
SELECT t.video_id,
       'context_windows',
       CASE
           WHEN EXISTS (SELECT 1 FROM clips c WHERE c.video_id = t.video_id AND c.updated_at > now() - interval '24 hours') THEN 120
           WHEN EXISTS (SELECT 1 FROM playback_positions p WHERE p.video_id = t.video_id AND p.updated_at > now() - interval '24 hours') THEN 130
           ELSE 160
       END,
       transcript_fingerprint(t.video_id),
       sqlc.arg(model_digest),
       sqlc.arg(prompt_version)
FROM video_transcripts t
JOIN videos v ON v.id = t.video_id
WHERE t.text <> ''
  AND NOT v.ingest_open
  AND NOT EXISTS (SELECT 1 FROM runtime_settings WHERE key='ml.paused' AND value='true'::jsonb)
  AND NOT EXISTS (
      SELECT 1 FROM ml_jobs stopped WHERE stopped.video_id=t.video_id AND stopped.kind='context_windows'
        AND stopped.status IN ('cancelled','paused') AND stopped.transcript_hash=transcript_fingerprint(t.video_id)
        AND stopped.prompt_version=sqlc.arg(prompt_version)
  )
  AND (
      COALESCE(v.duration_seconds, 0) <= 2700
      OR (
          jsonb_typeof(t.coverage) = 'array'
          AND jsonb_array_length(t.coverage) > 0
          AND EXISTS (
              SELECT 1 FROM jsonb_array_elements(t.coverage) seg
              WHERE (seg->>0)::float8 <= 1
                AND (seg->>1)::float8 >= v.duration_seconds - 1
          )
      )
      OR (
          COALESCE(v.duration_seconds, 0) > 2700
          AND (
              t.coverage IS NULL
              OR t.coverage = 'null'::jsonb
              OR (jsonb_typeof(t.coverage) = 'array' AND jsonb_array_length(t.coverage) = 0)
          )
          AND EXISTS (
              SELECT 1 FROM jsonb_array_elements(COALESCE(t.cues, '[]'::jsonb)) cue
              WHERE (cue->>'end')::float8 >= v.duration_seconds - 60
          )
      )
  )
  AND (
      EXISTS (SELECT 1 FROM clips c WHERE c.video_id = t.video_id AND c.updated_at > now() - interval '24 hours')
      OR EXISTS (SELECT 1 FROM playback_positions p WHERE p.video_id = t.video_id AND p.updated_at > now() - interval '24 hours')
      OR (sqlc.arg(include_recent_files)::boolean AND v.media = 'file' AND v.created_at > now() - interval '7 days')
  )
  AND NOT EXISTS (
      SELECT 1 FROM context_window_sets s
      WHERE s.video_id = t.video_id
        AND s.transcript_hash = transcript_fingerprint(t.video_id)
        AND (
            s.prompt_version = sqlc.arg(prompt_version)
            OR s.prompt_version ~ (sqlc.arg(prompt_version)::text || ':retry:[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$')
        )
        AND s.status = 'succeeded'
  )
ON CONFLICT (video_id, kind, transcript_hash, model_digest, prompt_version, input_hash) DO NOTHING;

-- CancelClaimableMLJobs takes queued, waiting, and in-flight jobs off the
-- line. Heartbeat then drops the worker. Explicit retry/enqueue can revive.
-- name: CancelClaimableMLJobs :execrows
WITH cancelled_requests AS (
    DELETE FROM requested_video_context
    WHERE sqlc.arg(kind)::text IN ('', 'context_windows') AND sqlc.arg(min_priority)::int <= 100
)
UPDATE ml_jobs
SET status = 'cancelled',
    locked_at = NULL,
    locked_by = '',
    lease_token = NULL,
    last_error = CASE WHEN last_error = '' THEN 'cancelled' ELSE last_error END,
    updated_at = now()
WHERE status IN ('queued', 'processing', 'waiting_model', 'waiting_assets', 'retry_wait', 'paused')
  AND (sqlc.arg(kind) = '' OR kind = sqlc.arg(kind))
  AND priority >= sqlc.arg(min_priority);

-- PauseMLJobs fences only in-flight work; queued rows remain claimable on resume.
-- name: PauseMLJobs :execrows
UPDATE ml_jobs
SET status = 'queued',
    locked_at = NULL,
    locked_by = '',
    lease_token = NULL,
    updated_at = now()
WHERE status = 'processing';

-- CancelMLJob cancels one non-terminal job, including an in-flight run.
-- name: CancelMLJob :execrows
WITH target AS MATERIALIZED (
    SELECT m.id FROM ml_jobs m WHERE m.id = sqlc.arg(id)
      AND 'cancel' = ANY(rewind_ml_status_actions(m.status)) FOR UPDATE
), detached AS (
    UPDATE stitch_jobs SET depends_on=NULL,
        hold_reason='',
        stage = CASE WHEN stage = 'held' THEN '' ELSE COALESCE(stage, '') END,
        updated_at=now()
    WHERE status='queued' AND depends_on IN (SELECT target.id FROM target)
)
UPDATE ml_jobs
SET status = 'cancelled',
    locked_at = NULL,
    locked_by = '',
    lease_token = NULL,
    last_error = CASE WHEN last_error = '' THEN 'cancelled' ELSE last_error END,
    updated_at = now()
WHERE ml_jobs.id IN (SELECT target.id FROM target);

-- ReleaseParkedMLJobs moves claimable sweep rows (priority >= 200) into the
-- active band. The caller passes plugin.PriorityReleased (160). Processing,
-- paused, succeeded, failed, and cancelled rows stay put. An empty kind
-- releases every kind, still only those live statuses.
-- name: ReleaseParkedMLJobs :execrows
UPDATE ml_jobs
SET priority = sqlc.arg(priority),
    updated_at = now()
WHERE status IN ('queued', 'retry_wait', 'waiting_model', 'waiting_assets')
  AND priority >= 200
  AND (sqlc.arg(kind) = '' OR kind = sqlc.arg(kind));

-- SetMLJobPriority reorders a claimable job. Lower runs first.
-- name: SetMLJobPriority :execrows
UPDATE ml_jobs
SET priority = sqlc.arg(priority),
    updated_at = now()
WHERE id = sqlc.arg(id)
  AND 'priority' = ANY(rewind_ml_status_actions(status));

-- name: ListMLRuntimeHealth :many
SELECT * FROM ml_runtime_health ORDER BY kind;

-- RetryMLJob requeues one operator-selected job without changing its uniqueness key.
-- The function returns zero when an active follow-on already occupies the slot.
-- name: RetryMLJob :one
SELECT rewind_retry_ml_job_if_available(sqlc.arg(id))::bigint AS rows_affected;

-- Explicit selected work may replace stopped scheduler aliases for the same policy.
-- Automatic enqueue never calls this; a friendly model name and its digest do
-- not create separate cancellation policies.
-- name: SupersedeStoppedMLJobPolicy :exec
UPDATE ml_jobs stopped SET status='superseded',updated_at=now()
WHERE stopped.video_id=sqlc.arg(video_id) AND stopped.kind=sqlc.arg(kind)
  AND stopped.status IN ('cancelled','paused')
  AND stopped.prompt_version=sqlc.arg(prompt_version)
  AND (
    (sqlc.arg(kind)::text IN ('diarize','audio_events') AND split_part(stopped.input_hash,':',1)=split_part(sqlc.arg(input_hash)::text,':',1))
    OR (sqlc.arg(kind)::text NOT IN ('diarize','audio_events') AND stopped.transcript_hash=sqlc.arg(transcript_hash))
  );

-- name: GetMLJobCard :one
SELECT j.id, j.video_id, j.kind, j.status, j.priority, j.transcript_hash, j.model_digest, j.prompt_version, j.attempts, j.last_error, j.locked_at, j.locked_by, j.created_at, j.updated_at, j.failure_count, j.lease_token, j.retry_at, j.checkpoint, j.range_start, j.range_end, j.retry_instructions, j.repair_transcript, j.input_hash, CASE WHEN j.status IN ('queued','waiting_model','waiting_assets','retry_wait') THEN COALESCE(NULLIF(rewind_ml_dependency_reason(j.video_id,j.kind,j.input_hash), ''), j.wait_reason) ELSE j.wait_reason END::text AS wait_reason, j.parked_by_runtime, j.attempt_cap_count, j.transport_failures, v.title AS video_title, v.duration_seconds, rewind_ml_allowed_actions(j.id, j.video_id, j.kind, j.status)::text[] AS allowed_actions
FROM ml_jobs j JOIN videos v ON v.id = j.video_id
WHERE j.id = sqlc.arg(id);
