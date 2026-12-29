-- Queries moved out of internal/mcp/censor_reexport.go.
-- The SQL text matches the previous Go statement.

-- source: inline:Prepare
-- name: CensorReexportPrepare :one
SELECT revision, COALESCE(NULLIF(format, ''), 'mp4'), COALESCE(NULLIF(quality, ''), 'high') FROM stitch_projects WHERE id=$1 AND created_by=$2;

-- source: inline:Prepare
-- name: CensorReexportPrepare2 :one
SELECT COALESCE(render_options, '{}'::jsonb) FROM stitch_jobs WHERE project_id=$1 AND COALESCE(render_kind, 'export') = 'export' AND status = 'ready' ORDER BY finished_at DESC NULLS LAST LIMIT 1;

-- source: inline:writePriority
-- name: CensorReexportWritePriority :execrows
UPDATE stitch_jobs SET priority = $2, updated_at = now() WHERE id = $1;
