-- name: SaveOverlapReadings :exec
INSERT INTO overlap_readings (video_id,source_fingerprint,turn_hash,readings)
VALUES ($1,$2,$3,$4)
ON CONFLICT (video_id) DO UPDATE SET
  source_fingerprint=EXCLUDED.source_fingerprint,
  turn_hash=EXCLUDED.turn_hash,
  readings=EXCLUDED.readings;

-- name: LoadOverlapReadings :one
SELECT r.readings FROM overlap_readings r
JOIN speaker_turns st ON st.video_id=r.video_id AND st.turn_hash=r.turn_hash
    AND st.source_fingerprint=r.source_fingerprint
WHERE r.video_id=$1 AND r.source_fingerprint=$2 AND r.turn_hash=$3;
