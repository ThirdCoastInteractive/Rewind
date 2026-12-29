-- Queries moved out of internal/mcp/show_segments.go.
-- The SQL text matches the previous Go statement.

-- source: inline:suggestShowSegments
-- name: ShowSegmentsSuggestShowSegments :one
SELECT vt.cues FROM video_transcripts vt JOIN videos v ON v.id = vt.video_id WHERE v.id = $1 ORDER BY CASE WHEN vt.lang::text = 'en' THEN 0 ELSE 1 END, vt.lang::text LIMIT 1;
