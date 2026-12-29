-- Queries moved out of internal/mcp/transcript_quality.go.
-- The SQL text matches the previous Go statement.

-- source: inline:queryTranscriptQuality
-- name: TranscriptQualityQueryTranscriptQuality :many
SELECT DISTINCT ON (t.video_id) t.video_id::text, t.lang::text, t.source, t.cues, t.coverage, COALESCE(v.duration_seconds, 0)
FROM video_transcripts t
JOIN videos v ON v.id = t.video_id
WHERE t.lang::text NOT LIKE '%-x-ytauto'
  AND ($1::uuid IS NULL OR t.video_id = $1)
ORDER BY t.video_id, CASE WHEN t.lang::text = 'en' THEN 0 ELSE 1 END, t.lang;
