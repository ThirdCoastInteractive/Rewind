-- Queries moved out of internal/download/watch.go.
-- The SQL text matches the previous Go statement.

-- source: inline:watchCapture
-- name: WatchWatchCapture :one
SELECT capture FROM watched_channels WHERE id = $1;
