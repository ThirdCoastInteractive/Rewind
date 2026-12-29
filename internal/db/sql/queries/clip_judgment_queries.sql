-- name: GetCurrentClipJudgment :one
SELECT a.*
FROM context_window_analyses a
JOIN context_windows cw ON cw.id = a.window_id
JOIN videos v ON v.id = cw.video_id
WHERE a.window_id = sqlc.arg(window_id)
  AND a.input_hash = sqlc.arg(input_hash)
  AND a.evidence_fingerprint = sqlc.arg(timeline_hash)
  AND a.transcript_hash = sqlc.arg(transcript_hash)
  AND a.provider = sqlc.arg(provider)
  AND a.model_digest = sqlc.arg(model_digest)
  AND a.rubric_version = sqlc.arg(rubric_version)
  AND a.start_ts = cw.start_ts
  AND a.end_ts = cw.end_ts
  AND a.transcript_hash = transcript_fingerprint(cw.video_id)
  AND a.status = 'succeeded'
  AND NOT cw.stale
LIMIT 1;

-- name: UpsertClipJudgmentCheckpoint :one
INSERT INTO context_window_analyses (
    window_id, input_hash, evidence_fingerprint, transcript_hash, transcript_version, provider, model_digest, model_identity,
    rubric_version, start_ts, end_ts, features, judgments, policy_version, rank, status, error
)
VALUES (
    sqlc.arg(window_id), sqlc.arg(input_hash), sqlc.arg(evidence_fingerprint), sqlc.arg(transcript_hash), sqlc.arg(transcript_version),
    sqlc.arg(provider), sqlc.arg(model_digest), sqlc.arg(model_identity), sqlc.arg(rubric_version),
    sqlc.arg(start_ts), sqlc.arg(end_ts), sqlc.arg(features)::jsonb, sqlc.arg(judgments)::jsonb,
    sqlc.arg(policy_version), sqlc.arg(rank), sqlc.arg(status), sqlc.arg(error)
)
ON CONFLICT (window_id, input_hash, provider, model_digest, rubric_version)
DO UPDATE SET
    evidence_fingerprint = EXCLUDED.evidence_fingerprint,
    transcript_hash = EXCLUDED.transcript_hash,
    transcript_version = EXCLUDED.transcript_version,
    model_identity = EXCLUDED.model_identity,
    start_ts = EXCLUDED.start_ts,
    end_ts = EXCLUDED.end_ts,
    features = EXCLUDED.features,
    judgments = EXCLUDED.judgments,
    policy_version = EXCLUDED.policy_version,
    rank = EXCLUDED.rank,
    status = EXCLUDED.status,
    error = EXCLUDED.error,
    updated_at = NOW()
RETURNING *;

-- name: MarkClipJudgmentsStaleForWindow :exec
UPDATE context_window_analyses
SET status = 'stale', updated_at = NOW()
WHERE window_id = sqlc.arg(window_id)
  AND (start_ts <> sqlc.arg(start_ts) OR end_ts <> sqlc.arg(end_ts));

-- name: MarkClipJudgmentsStaleForVideo :exec
UPDATE context_window_analyses a
SET status = 'stale', updated_at = NOW()
FROM context_windows cw
WHERE cw.id = a.window_id AND cw.video_id = sqlc.arg(video_id)
  AND a.evidence_fingerprint <> sqlc.arg(timeline_hash)
  AND a.status IN ('succeeded','processing');

-- name: ListCurrentClipJudgmentsForVideo :many
SELECT DISTINCT ON (cw.id)
       a.window_id, a.start_ts, a.end_ts, a.provider, a.model_digest, a.model_identity,
       a.rubric_version, a.features, a.judgments, a.policy_version, a.rank, a.status
FROM context_window_analyses a
JOIN context_windows cw ON cw.id = a.window_id
JOIN videos v ON v.id = cw.video_id
WHERE cw.video_id = sqlc.arg(video_id)
  AND a.status = 'succeeded'
  AND a.start_ts = cw.start_ts
  AND a.end_ts = cw.end_ts
  AND a.transcript_hash = (SELECT transcript_fingerprint(sqlc.arg(video_id)))
  AND NOT cw.stale
ORDER BY cw.id, a.updated_at DESC;


-- name: EnqueueClipJudgmentJobs :exec
INSERT INTO ml_jobs(video_id, kind, priority, transcript_hash, model_digest, prompt_version, input_hash)
SELECT sqlc.arg(video_id), 'clip_judgment', 145, sqlc.arg(transcript_hash),
       sqlc.arg(model_digest), sqlc.arg(prompt_version), sqlc.arg(input_hash)
WHERE EXISTS (
    SELECT 1 FROM context_windows cw
    WHERE cw.video_id = sqlc.arg(video_id) AND NOT cw.stale
      AND cw.end_ts - cw.start_ts > 0 AND cw.end_ts - cw.start_ts <= 180
      AND (cw.kind = 'short' OR (cw.kind = 'window' AND cw.origin IN ('user', 'mcp')))
)
ON CONFLICT (video_id, kind, transcript_hash, model_digest, prompt_version, input_hash) DO NOTHING;

-- name: ListClipJudgmentCandidateVideoIDs :many
SELECT DISTINCT cw.video_id
FROM context_windows cw
JOIN videos v ON v.id = cw.video_id
WHERE NOT cw.stale AND v.transcript_version = cw.transcript_version
  AND cw.end_ts - cw.start_ts > 0 AND cw.end_ts - cw.start_ts <= 180
  AND (cw.kind = 'short' OR (cw.kind = 'window' AND cw.origin IN ('user', 'mcp')))
  AND (sqlc.narg(after_video_id)::uuid IS NULL OR cw.video_id > sqlc.narg(after_video_id)::uuid)
ORDER BY cw.video_id
LIMIT sqlc.arg(page_limit);

-- name: GetPublishClipJudgment :one
SELECT a.judgments
FROM context_windows cw
JOIN context_window_analyses a ON a.window_id = cw.id
WHERE cw.video_id = sqlc.arg(video_id)
  AND NOT cw.stale AND a.status = 'succeeded'
  AND a.start_ts = cw.start_ts AND a.end_ts = cw.end_ts
  AND a.transcript_hash = transcript_fingerprint(cw.video_id)
  AND a.rubric_version = sqlc.arg(rubric_version)
  AND abs(a.start_ts - sqlc.arg(start_ts)::double precision) <= sqlc.arg(tolerance)::double precision
  AND abs(a.end_ts - sqlc.arg(end_ts)::double precision) <= sqlc.arg(tolerance)::double precision
ORDER BY a.updated_at DESC
LIMIT 1;







