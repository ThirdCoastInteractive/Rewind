-- Queries moved out of cmd/web/handlers/content/analyzer_subject.go.
-- The SQL text matches the previous Go statement.

-- source: enqueueChapterJobsSQL
-- name: EnqueueChapterJobs :exec
INSERT INTO ml_jobs (
    video_id, kind, status, priority, transcript_hash, model_digest, prompt_version
)
SELECT posted.id, 'context_windows', 'queued', 100, fp.hash, '', $2
FROM unnest($1::uuid[]) AS posted(id)
CROSS JOIN LATERAL (
    SELECT transcript_fingerprint(posted.id) AS hash
) fp
WHERE fp.hash IS NOT NULL
  AND btrim(fp.hash) <> ''
  AND NOT EXISTS (
    SELECT 1 FROM ml_jobs j
    WHERE j.video_id = posted.id
      AND j.kind = 'context_windows'
      AND j.status IN ('queued', 'processing', 'waiting_model', 'waiting_assets', 'retry_wait')
  )
ON CONFLICT (video_id, kind, transcript_hash, model_digest, prompt_version, input_hash) DO NOTHING;

-- source: requeueChapterJobsSQL
-- name: RequeueChapterJobs :exec
UPDATE ml_jobs j
SET status = 'queued',
    priority = 100,
    failure_count = 0,
    retry_at = now(),
    last_error = '',
    locked_at = NULL,
    locked_by = '',
    lease_token = NULL,
    updated_at = now()
WHERE j.video_id = ANY($1::uuid[])
  AND j.kind = 'context_windows'
  AND j.prompt_version = $2
  AND j.model_digest = ''
  AND j.transcript_hash <> ''
  AND j.transcript_hash = transcript_fingerprint(j.video_id)
  AND j.status IN ('failed', 'cancelled', 'superseded', 'paused')
  AND NOT EXISTS (
    SELECT 1 FROM ml_jobs active
    WHERE active.video_id = j.video_id
      AND active.kind = 'context_windows'
      AND active.status IN ('queued', 'processing', 'waiting_model', 'waiting_assets', 'retry_wait')
  );
