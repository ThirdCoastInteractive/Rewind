-- Queries moved out of internal/mcp/export_queue_service.go.
-- The SQL text matches the previous Go statement.

-- source: frameLaneCountSQL
-- name: FrameLaneCount :one
SELECT
    COUNT(*) FILTER (WHERE status = 'queued')::bigint,
    COUNT(*) FILTER (WHERE status = 'processing')::bigint,
    COALESCE(GREATEST(0, FLOOR(EXTRACT(EPOCH FROM (NOW() - MIN(created_at) FILTER (WHERE status = 'queued')))))::bigint, 0)
FROM stitch_jobs
WHERE status IN ('queued', 'processing')
  AND status <> 'cancelled'
  AND COALESCE(render_kind, 'export') <> 'export'
  AND ($1::uuid IS NULL OR created_by = $1);

-- source: stitchCensorResultSQL
-- name: StitchCensorResult :many
SELECT id::text,
       CASE
         WHEN status IN ('queued', 'processing') THEN jsonb_build_object('status', 'pending')
         WHEN $2::bool THEN censor_result::jsonb
         WHEN jsonb_typeof(censor_result::jsonb) = 'object' THEN censor_result::jsonb - 'spans'
         ELSE censor_result::jsonb
       END
FROM stitch_jobs
WHERE id = ANY($1::uuid[])
  AND (censor_result IS NOT NULL OR (status IN ('queued', 'processing') AND COALESCE(render_kind, 'export') = 'export'));

-- source: frameCancelCountSQL
-- name: FrameCancelCount :one
SELECT COUNT(*)::bigint FROM stitch_jobs WHERE 
status = 'queued'
AND status <> 'cancelled'
AND COALESCE(render_kind, 'export') <> 'export'
AND ($1::uuid IS NULL OR project_id = $1)
AND ($2::timestamptz IS NULL OR created_at < $2)
AND ($3::uuid IS NULL OR created_by = $3);

-- source: frameCancelUpdateSQL
-- name: FrameCancelUpdate :execrows
UPDATE stitch_jobs
SET status = 'cancelled',
    updated_at = NOW(),
    finished_at = NOW(),
    locked_at = NULL,
    locked_by = NULL,
    pid = NULL
WHERE 
status = 'queued'
AND status <> 'cancelled'
AND COALESCE(render_kind, 'export') <> 'export'
AND ($1::uuid IS NULL OR project_id = $1)
AND ($2::timestamptz IS NULL OR created_at < $2)
AND ($3::uuid IS NULL OR created_by = $3);
