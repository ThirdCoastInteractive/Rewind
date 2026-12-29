-- name: ListHiddenAudioSpeakers :many
SELECT speaker
FROM video_hidden_speakers
WHERE video_id = sqlc.arg(video_id)
  AND source_fingerprint = sqlc.arg(source_fingerprint)
  AND turn_hash = sqlc.arg(turn_hash)
ORDER BY speaker;

-- name: HideAudioSpeaker :exec
INSERT INTO video_hidden_speakers (video_id, source_fingerprint, turn_hash, speaker)
VALUES (sqlc.arg(video_id), sqlc.arg(source_fingerprint), sqlc.arg(turn_hash), sqlc.arg(speaker))
ON CONFLICT (video_id, source_fingerprint, turn_hash, speaker) DO NOTHING;

-- name: RestoreAudioSpeaker :exec
DELETE FROM video_hidden_speakers
WHERE video_id = sqlc.arg(video_id)
  AND source_fingerprint = sqlc.arg(source_fingerprint)
  AND turn_hash = sqlc.arg(turn_hash)
  AND speaker = sqlc.arg(speaker);
