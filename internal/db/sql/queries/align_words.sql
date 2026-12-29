-- name: EnqueueAlignWords :one
INSERT INTO ml_jobs(
    video_id, kind, status, priority, transcript_hash, model_digest, prompt_version, input_hash, range_start, range_end
) VALUES (
    sqlc.arg(video_id), 'align_words', 'queued', sqlc.arg(priority),
    sqlc.arg(transcript_hash), 'whisperx-source-v1', 'align-words-v3', sqlc.arg(input_hash),
    sqlc.narg(range_start), sqlc.narg(range_end)
)
ON CONFLICT (video_id, kind, transcript_hash, model_digest, prompt_version, input_hash)
DO UPDATE SET
    priority = LEAST(ml_jobs.priority, EXCLUDED.priority),
    status = CASE WHEN sqlc.arg(retry_stopped)::boolean AND ml_jobs.status IN ('failed', 'cancelled', 'succeeded') THEN 'queued' ELSE ml_jobs.status END,
    attempt_cap_count = CASE WHEN sqlc.arg(retry_stopped)::boolean AND ml_jobs.status IN ('failed', 'cancelled', 'succeeded') THEN 0 ELSE ml_jobs.attempt_cap_count END,
    failure_count = CASE WHEN sqlc.arg(retry_stopped)::boolean AND ml_jobs.status IN ('failed', 'cancelled', 'succeeded') THEN 0 ELSE ml_jobs.failure_count END,
    transport_failures = CASE WHEN sqlc.arg(retry_stopped)::boolean AND ml_jobs.status IN ('failed', 'cancelled', 'succeeded') THEN 0 ELSE ml_jobs.transport_failures END,
    last_error = CASE WHEN sqlc.arg(retry_stopped)::boolean AND ml_jobs.status IN ('failed', 'cancelled', 'succeeded') THEN '' ELSE ml_jobs.last_error END,
    wait_reason = CASE WHEN sqlc.arg(retry_stopped)::boolean AND ml_jobs.status IN ('failed', 'cancelled', 'succeeded') THEN '' ELSE ml_jobs.wait_reason END,
    retry_at = CASE WHEN sqlc.arg(retry_stopped)::boolean AND ml_jobs.status IN ('failed', 'cancelled', 'succeeded') THEN now() ELSE ml_jobs.retry_at END,
    updated_at = now()
RETURNING id, status;

-- A partial repair changes the fingerprint that the next attempt reads.
-- Keep its retry budget and deduplication key together. An older restored
-- transcript may already own this identity, so never displace another job.
-- name: CheckpointAlignmentFingerprint :exec
WITH checkpoint AS MATERIALIZED (
    SELECT transcript_fingerprint(sqlc.arg(video_id)) AS fingerprint
)
UPDATE ml_jobs AS job
SET transcript_hash = checkpoint.fingerprint
FROM checkpoint
WHERE job.id = sqlc.arg(id) AND job.video_id = sqlc.arg(video_id)
  AND job.kind = 'align_words' AND job.status = 'processing'
  AND job.lease_token = sqlc.arg(lease_token)
  AND checkpoint.fingerprint IS NOT NULL
  AND NOT EXISTS (
      SELECT 1 FROM ml_jobs AS other
      WHERE other.video_id = job.video_id AND other.kind = job.kind
        AND other.transcript_hash = checkpoint.fingerprint
        AND other.model_digest = job.model_digest
        AND other.prompt_version = job.prompt_version
        AND other.input_hash = job.input_hash
  );

-- name: TranscriptRepairBackup :one
SELECT b.job_id, b.transcript
FROM transcript_repair_backups b
JOIN ml_jobs j ON j.id = b.job_id
WHERE b.job_id = sqlc.arg(job_id) AND j.video_id = sqlc.arg(video_id);

-- name: TranscriptRestoreTarget :one
-- Resolve the snapshot and the current state of its own language in one read.
-- A change to the track identity, text, timestamps, raw captions or backup
-- invalidates the preview even if English is an unchanged primary track.
WITH snapshot AS MATERIALIZED (
    SELECT b.job_id, b.transcript
    FROM transcript_repair_backups b JOIN ml_jobs j ON j.id=b.job_id
    WHERE j.video_id=sqlc.arg(video_id)
      AND (sqlc.narg(job_id)::uuid IS NULL OR b.job_id=sqlc.narg(job_id))
    ORDER BY b.created_at DESC,b.job_id DESC LIMIT 1
)
SELECT s.job_id,s.transcript,
    encode(sha256(convert_to(jsonb_build_array(s.job_id,t.id,t.lang::text,t.text,t.cues,t.raw,s.transcript)::text,'UTF8')),'hex')::text AS state_hash
FROM snapshot s JOIN video_transcripts t
  ON t.video_id=sqlc.arg(video_id) AND t.lang::text=s.transcript->>'lang';

-- name: RestoreSavedTranscript :execrows
UPDATE video_transcripts
SET text=sqlc.arg(text), search=to_tsvector('simple',sqlc.arg(text)),
    cues=sqlc.arg(cues), raw=sqlc.arg(raw), updated_at=now()
WHERE video_id=sqlc.arg(video_id) AND lang=sqlc.arg(lang);
