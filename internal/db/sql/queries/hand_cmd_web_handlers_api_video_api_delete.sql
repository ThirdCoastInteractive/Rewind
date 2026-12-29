-- Queries moved out of cmd/web/handlers/api/video_api/delete.go.
-- The SQL text matches the previous Go statement.

-- source: inline:deleteVideoDB
-- name: DeleteDeleteVideoDB :exec
DELETE FROM context_window_chunks WHERE set_id IN (SELECT id FROM context_window_sets WHERE video_id = $1);
