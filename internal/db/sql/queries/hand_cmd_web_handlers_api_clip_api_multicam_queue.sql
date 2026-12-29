-- Queries moved out of cmd/web/handlers/api/clip_api/multicam_queue.go.
-- The SQL text matches the previous Go statement.

-- source: inline:insertMulticamJob
-- name: MulticamQueueInsertMulticamJob :exec
UPDATE stitch_jobs SET render_options = $2::jsonb WHERE id = $1;
