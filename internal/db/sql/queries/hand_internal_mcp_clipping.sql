-- Queries moved out of internal/mcp/clipping.go.
-- The SQL text matches the previous Go statement.

-- source: inline:stitchProjectUpdateResult
-- name: ClippingStitchProjectUpdateResult :one
SELECT revision, updated_at FROM stitch_projects WHERE id=$1 AND created_by=$2;
