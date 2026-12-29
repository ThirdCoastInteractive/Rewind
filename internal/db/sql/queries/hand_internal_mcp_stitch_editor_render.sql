-- Queries moved out of internal/mcp/stitch_editor_render.go.
-- The SQL text matches the previous Go statement.

-- source: inline:stitchJobCensorResult
-- name: StitchEditorRenderStitchJobCensorResult :one
SELECT censor_result FROM stitch_jobs WHERE id=$1;
