-- Queries moved out of internal/mcp/audio_edit.go.
-- The SQL text matches the previous Go statement.

-- source: inline:loadCueStarts
-- name: AudioEditLoadCueStarts :one
SELECT vt.cues FROM video_transcripts vt WHERE vt.video_id = $1 ORDER BY CASE WHEN vt.lang::text = 'en' THEN 0 ELSE 1 END, vt.lang::text LIMIT 1;
