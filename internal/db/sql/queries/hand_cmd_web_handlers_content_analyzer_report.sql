-- Queries moved out of cmd/web/handlers/content/analyzer_report.go.
-- The SQL text matches the previous Go statement.

-- source: analyzerRecountSQL
-- name: AnalyzerRecount :exec
UPDATE channel_analyzer
SET dirty_at = NOW()
WHERE channel_id = ANY($1::uuid[]);
