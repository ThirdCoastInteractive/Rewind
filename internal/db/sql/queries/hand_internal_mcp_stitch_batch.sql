-- Queries moved out of internal/mcp/stitch_batch.go.
-- The SQL text matches the previous Go statement.

-- source: listCallerStitchRenderJobsSQL
-- name: ListCallerStitchRenderJobs :many
SELECT id,
       project_id,
       COALESCE(render_kind, 'export'),
       status,
       progress_pct,
       COALESCE(file_path, ''),
       COALESCE(format, ''),
       created_at
FROM stitch_jobs
WHERE created_by = $1
  AND COALESCE(render_kind, 'export') IN ('export', 'preview', 'frame')
ORDER BY created_at DESC
LIMIT $2;
