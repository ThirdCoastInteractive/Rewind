-- Queries moved out of cmd/web/handlers/api/stitch_api/live_preview.go.
-- The SQL text matches the previous Go statement.

-- source: inline:LiveTimeline
-- name: LivePreviewLiveTimeline :one
SELECT title, probe_data FROM videos WHERE id = $1;
