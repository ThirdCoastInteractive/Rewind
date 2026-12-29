-- Queries moved out of cmd/web/handlers/api/thumbnail_api/thumbnail.go.
-- The SQL text matches the previous Go statement.

-- source: inline:buildEditor
-- name: ThumbnailBuildEditor :one
SELECT thumbnail_id FROM stitch_projects WHERE id=$1 AND created_by=$2;
