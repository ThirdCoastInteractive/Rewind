-- Queries moved out of cmd/web/handlers/api/stitch_api/stream.go.
-- The SQL text matches the previous Go statement.

-- source: inline:stitchRenderKind
-- name: StreamStitchRenderKind :one
SELECT COALESCE(render_kind, 'export') FROM stitch_jobs WHERE id = $1;
