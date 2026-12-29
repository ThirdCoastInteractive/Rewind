-- Queries moved out of internal/people/segments.go.
-- The SQL text matches the previous Go statement.

-- source: segmentsSQL
-- name: Segments :many
SELECT i.video_id::text, i.speaker, st.turns
FROM video_speaker_identities i
LEFT JOIN speaker_turns st
  ON st.video_id = i.video_id
 AND st.source_fingerprint = i.source_fingerprint
 AND st.turn_hash = i.turn_hash
WHERE i.person_id = $1
  AND ($2::uuid IS NULL OR i.video_id = $2)
ORDER BY i.video_id, i.speaker;

-- source: inline:ShowCast
-- name: SegmentsShowCast :one
SELECT EXISTS (SELECT 1 FROM creators WHERE id = $1);
