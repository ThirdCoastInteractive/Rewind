-- name: UpsertSpeakerTurns :exec
INSERT INTO speaker_turns (video_id, model, fingerprint, turns, source, source_fingerprint, turn_hash, analysis_fingerprint)
VALUES (sqlc.arg(video_id), sqlc.arg(model), sqlc.arg(fingerprint), sqlc.arg(turns), sqlc.arg(source), sqlc.arg(source_fingerprint), sqlc.arg(turn_hash), sqlc.arg(analysis_fingerprint))
ON CONFLICT (video_id) DO UPDATE SET
    model = EXCLUDED.model,
    fingerprint = EXCLUDED.fingerprint,
    turns = EXCLUDED.turns,
    source = EXCLUDED.source,
    source_fingerprint = EXCLUDED.source_fingerprint,
    turn_hash = EXCLUDED.turn_hash,
    analysis_fingerprint = EXCLUDED.analysis_fingerprint,
    updated_at = now();

-- name: StampSpeakerAnalysisFingerprint :exec
UPDATE speaker_turns
SET analysis_fingerprint = sqlc.arg(analysis_fingerprint),
    updated_at = now()
WHERE video_id = sqlc.arg(video_id)
  AND analysis_fingerprint = '';

-- name: GetSpeakerTurns :one
SELECT video_id, model, fingerprint, turns, source, source_fingerprint, turn_hash, analysis_fingerprint, created_at, updated_at
FROM speaker_turns
WHERE video_id = sqlc.arg(video_id);

-- name: ListVideosNeedingDiarize :many
SELECT v.id AS video_id
FROM videos v
WHERE (v.video_path IS NOT NULL OR v.file_hash IS NOT NULL)
  AND NOT EXISTS (
      SELECT 1 FROM speaker_turns s
      WHERE s.video_id = v.id
        AND s.fingerprint = sqlc.arg(fingerprint)
        AND s.source_fingerprint <> ''
  )
ORDER BY v.updated_at DESC
LIMIT sqlc.arg(row_limit);
