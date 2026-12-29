-- Queries moved out of internal/mcp/deletes.go.
-- The SQL text matches the previous Go statement.

-- source: deleteMLJobSQL
-- name: DeleteMLJob :execrows
DELETE FROM ml_jobs WHERE id = $1 AND status IN ('queued', 'failed');

-- source: cancelStitchRenderJobSQL
-- name: CancelStitchRenderJob :execrows
UPDATE stitch_jobs
SET status = 'cancelled',
    updated_at = NOW(),
    finished_at = NOW()
WHERE id = $1
  AND status IN ('queued', 'processing');
