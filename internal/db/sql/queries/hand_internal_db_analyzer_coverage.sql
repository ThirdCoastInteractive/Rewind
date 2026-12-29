-- Queries moved out of internal/db/analyzer_coverage.go.
-- The SQL text matches the previous Go statement.

-- source: setVideoTranscriptCoverageSQL
-- name: SetVideoTranscriptCoverageQuery :exec
UPDATE videos SET transcript_coverage = $2, updated_at = NOW() WHERE id = $1;

-- source: markChannelAnalyzerDirtySQL
-- name: MarkChannelAnalyzerDirtyQuery :exec
UPDATE channel_analyzer SET dirty_at = NOW()
WHERE channel_id = (SELECT channel_row_id FROM videos WHERE id = $1)
  AND (dirty_at IS NULL OR dirty_at < NOW() - INTERVAL '1 minute');

-- source: videoDurationSecondsSQL
-- name: VideoDurationSecondsQuery :one
SELECT duration_seconds FROM videos WHERE id=$1;

-- source: inline:VideoTranscriptCoverageState
-- name: AnalyzerCoverageVideoTranscriptCoverageState :one
SELECT duration_seconds, transcript_coverage FROM videos WHERE id=$1;
