-- Queries moved out of cmd/web/handlers/api/clip_api/delete.go.
-- The SQL text matches the previous Go statement.

-- source: inline:removeClipExportFiles
-- name: DeleteRemoveClipExportFiles :many
SELECT file_path FROM clip_exports WHERE clip_id = $1 AND file_path <> '';
