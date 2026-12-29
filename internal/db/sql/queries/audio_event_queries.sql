-- name: UpsertAudioEventSet :one
INSERT INTO audio_event_sets(video_id, source_fingerprint, model_digest, config_hash, status, coverage, config_version)
VALUES (sqlc.arg(video_id), sqlc.arg(source_fingerprint), sqlc.arg(model_digest), sqlc.arg(config_hash), sqlc.arg(status), sqlc.arg(coverage)::jsonb, sqlc.arg(config_version))
ON CONFLICT (video_id, source_fingerprint, model_digest, config_hash) DO UPDATE SET
    status = EXCLUDED.status,
    config_version = EXCLUDED.config_version,
    coverage = EXCLUDED.coverage,
    updated_at = NOW()
RETURNING id;

-- name: AudioEventSetSucceeded :one
SELECT EXISTS (
    SELECT 1
    FROM audio_event_sets
    WHERE video_id = sqlc.arg(video_id)
      AND source_fingerprint = sqlc.arg(source_fingerprint)
      AND model_digest = sqlc.arg(model_digest)
      AND config_hash = sqlc.arg(config_hash)
      AND status = 'succeeded'
)::boolean;

-- name: DeleteMediaEventsForSet :exec
DELETE FROM media_events WHERE set_id = sqlc.arg(set_id);

-- name: InsertMediaEvent :exec
INSERT INTO media_events(set_id, ordinal, kind, start_ts, end_ts, score_peak, score_mean)
VALUES (sqlc.arg(set_id), sqlc.arg(ordinal), sqlc.arg(kind), sqlc.arg(start_ts), sqlc.arg(end_ts), sqlc.arg(score_peak), sqlc.arg(score_mean));

-- name: GetLatestAudioEventSet :one
SELECT id, source_fingerprint, model_digest, config_hash, status, coverage
FROM audio_event_sets
WHERE video_id = sqlc.arg(video_id)
ORDER BY created_at DESC
LIMIT 1;

-- name: ListMediaEventsForSet :many
SELECT kind, start_ts, end_ts, score_peak, score_mean
FROM media_events
WHERE set_id = sqlc.arg(set_id)
ORDER BY start_ts, ordinal;

-- Audio extraction is media-only and does not depend on transcript availability.
-- Demand means a context job is active, the video has recent playback or clip
-- activity, or a local file was archived recently. Historical generated context
-- rows are evidence, not ongoing user demand.
-- name: ListVideosForAudioEventDemand :many
SELECT v.id AS video_id
FROM videos v
WHERE v.video_path IS NOT NULL
  AND btrim(v.video_path) <> ''
  AND v.media <> 'metadata'
  AND v.id > COALESCE(sqlc.narg(after_video_id)::uuid, '00000000-0000-0000-0000-000000000000'::uuid)
  AND (
    EXISTS (
      SELECT 1
      FROM ml_jobs j
      WHERE j.video_id = v.id
        AND j.kind IN ('context_windows', 'diarize', 'voice_match', 'refine_boundaries', 'clip_judgment')
        AND j.status IN ('queued','processing','waiting_assets','waiting_model','retry_wait')
    )
    OR EXISTS (
      SELECT 1 FROM clips c
      WHERE c.video_id = v.id AND c.updated_at > now() - interval '24 hours'
    )
    OR EXISTS (
      SELECT 1 FROM playback_positions p
      WHERE p.video_id = v.id AND p.updated_at > now() - interval '24 hours'
    )
    OR (v.media = 'file' AND v.created_at > now() - interval '7 days')
  )
ORDER BY v.id
LIMIT sqlc.arg(row_limit);

-- Explicit archive backfill remains opt-in.
-- name: ListVideosForAudioEventBackfill :many
SELECT v.id AS video_id
FROM videos v
WHERE v.video_path IS NOT NULL
  AND v.video_path <> ''
  AND NOT EXISTS (
    SELECT 1 FROM audio_event_sets s
    WHERE s.video_id = v.id
      AND s.model_digest = sqlc.arg(model_digest)
      AND s.config_hash = sqlc.arg(config_hash)
      AND s.status = 'succeeded'
)
ORDER BY v.created_at DESC
LIMIT sqlc.arg(row_limit);

-- Only succeeded evidence for the exact source/config may feed diarization.
-- A requested replacement must finish before downstream work consumes it.
-- name: GetAudioEventSetForDiarize :one
SELECT s.id, s.source_fingerprint, s.model_digest, s.config_hash, s.status, s.coverage, s.updated_at
FROM audio_event_sets s
WHERE s.video_id = sqlc.arg(video_id)
  AND s.source_fingerprint = sqlc.arg(source_fingerprint)
  AND s.config_hash = sqlc.arg(config_hash)
  AND s.status = 'succeeded'
  AND NOT EXISTS (
      SELECT 1 FROM ml_jobs j WHERE j.video_id = s.video_id
        AND j.kind = 'audio_events' AND j.input_hash = s.source_fingerprint
        AND j.status IN ('queued', 'processing', 'waiting_model', 'waiting_assets', 'retry_wait', 'paused')
  )
ORDER BY s.updated_at DESC, s.id
LIMIT 1;
