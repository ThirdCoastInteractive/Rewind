-- RecoverFailedArchiveMLJobs resumes current work with a known recovery path.
-- A durable receipt gives each failed job one automatic recovery, even when the
-- worker restarts or the same inference error recurs after the recovery.
-- name: RecoverFailedArchiveMLJobs :many
WITH maintenance AS MATERIALIZED (
    SELECT pg_try_advisory_xact_lock(hashtextextended('rewind:archive-ml-recovery', 0)) AS locked
), capacity AS (
    SELECT kind, count(*) AS active
    FROM ml_jobs WHERE kind = ANY(sqlc.arg(kinds)::text[])
      AND status IN ('queued','processing','retry_wait','waiting_model','waiting_assets')
    GROUP BY kind
), candidates AS MATERIALIZED (
    -- Reject unrecognized errors and full queues before reading videos,
    -- comparing job history or computing any transcript fingerprints.
    SELECT j.id, j.kind, j.video_id, j.updated_at, j.created_at, j.transcript_hash,
        archive_ml_recovery_reason(j.kind, j.last_error, j.wait_reason) AS reason,
        sqlc.arg(limit_per_kind)::int - COALESCE(c.active, 0) AS slots
    FROM maintenance m CROSS JOIN ml_jobs j
    LEFT JOIN capacity c ON c.kind = j.kind
    JOIN ml_runtime_health h ON h.kind = CASE j.kind
        WHEN 'face_index' THEN 'vision' WHEN 'visual_index' THEN 'vision'
        WHEN 'speech_tone' THEN 'textcls' WHEN 'context_windows' THEN 'ollama'
        WHEN 'clip_judgment' THEN 'ollama' WHEN 'transcribe' THEN 'whisper' ELSE j.kind END
    WHERE m.locked AND j.status = 'failed' AND j.kind = ANY(sqlc.arg(kinds)::text[])
      AND archive_ml_recovery_reason(j.kind, j.last_error, j.wait_reason) IS NOT NULL
      AND COALESCE(c.active, 0) < sqlc.arg(limit_per_kind)::int
      AND NOT EXISTS (SELECT 1 FROM runtime_settings WHERE key = 'ml.paused' AND value = 'true'::jsonb)
      AND NOT EXISTS (SELECT 1 FROM ml_job_recoveries r WHERE r.job_id = j.id)
      AND h.last_error = '' AND h.retry_at <= now()
      AND h.verified_at > GREATEST(j.updated_at, now() - interval '2 minutes')
      AND (j.kind <> 'transcribe' OR (
            j.range_start IS NULL AND j.range_end IS NULL AND NOT j.repair_transcript
            AND j.prompt_version <> 'asr-replace'))
), eligible AS MATERIALIZED (
    SELECT j.id, j.kind, j.video_id, j.updated_at, j.transcript_hash, j.reason, j.slots
    FROM candidates j JOIN videos v ON v.id = j.video_id
    WHERE v.media = 'file' AND v.deleted_at IS NULL AND NOT v.ingest_open
      AND NULLIF(btrim(v.video_path), '') IS NOT NULL
      AND NOT COALESCE(v.automation_hold->'kinds' ?| ARRAY['all',j.kind], false)
      AND (j.kind <> 'face_index' OR COALESCE(
            (SELECT enabled FROM face_index_selections WHERE video_id = v.id),
            (SELECT enabled FROM face_index_selections WHERE channel_id = v.channel_row_id), false))
      AND NOT EXISTS (
          SELECT 1 FROM ml_jobs peer WHERE peer.video_id = j.video_id AND peer.kind = j.kind AND peer.id <> j.id
          AND (j.kind <> 'transcribe' OR (peer.range_start IS NULL AND peer.range_end IS NULL
               AND NOT peer.repair_transcript AND peer.prompt_version <> 'asr-replace'))
          AND (peer.status IN ('queued','processing','retry_wait','waiting_model','waiting_assets','paused')
               OR (peer.updated_at, peer.created_at, peer.id) > (j.updated_at, j.created_at, j.id))
      )
), ranked AS (
    SELECT e.*, row_number() OVER (PARTITION BY e.kind ORDER BY e.updated_at DESC, e.id) AS position
    FROM eligible e
    WHERE (e.kind <> 'transcribe' OR EXISTS (
           SELECT 1 FROM archive_caption_coverage c
           WHERE c.video_id = e.video_id AND c.state = 'needs_attention'))
      AND (e.kind NOT IN ('context_windows','clip_judgment','speech_tone')
           OR e.transcript_hash = '' OR e.transcript_hash = transcript_fingerprint(e.video_id))
), selected AS (
    SELECT j.id, r.reason FROM ranked r
    JOIN ml_jobs j ON j.id = r.id
    WHERE r.position <= r.slots
      AND j.status = 'failed'
    ORDER BY j.id FOR UPDATE OF j SKIP LOCKED
), receipts AS (
    INSERT INTO ml_job_recoveries(job_id, reason)
    SELECT id, reason FROM selected ON CONFLICT DO NOTHING
    RETURNING job_id, reason
)
UPDATE ml_jobs j
SET status = 'queued', failure_count = 0, attempt_cap_count = 0, transport_failures = 0,
    retry_at = now(), last_error = '', wait_reason = '', locked_at = NULL, locked_by = '',
    lease_token = NULL, updated_at = now()
FROM receipts r WHERE j.id = r.job_id
RETURNING j.id, j.video_id, j.kind, r.reason;
