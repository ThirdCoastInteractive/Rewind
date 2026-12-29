-- Queries moved out of internal/db/analyzer_dirty.go.
-- The SQL text matches the previous Go statement.

-- source: inline:TouchChannelAnalyzer
-- name: AnalyzerDirtyTouchChannelAnalyzer :exec
UPDATE channel_analyzer
SET dirty_at = NOW()
WHERE channel_id = $1
  AND (dirty_at IS NULL OR dirty_at < NOW() - INTERVAL '1 minute');

-- source: inline:SetVideoAvailability
-- name: AnalyzerDirtySetVideoAvailability :exec
UPDATE videos SET availability = $2, availability_at = NOW() WHERE id = $1;
