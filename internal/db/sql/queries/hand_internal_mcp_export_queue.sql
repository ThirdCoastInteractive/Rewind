-- Queries moved out of internal/mcp/export_queue.go.
-- The SQL text matches the previous Go statement.

-- source: exportCancelCountSQL
-- name: ExportCancelCount :one
SELECT COUNT(*) 
FROM stitch_jobs j
LEFT JOIN stitch_projects p ON p.id = j.project_id
LEFT JOIN LATERAL (
    SELECT
        CASE
            WHEN COALESCE(j.document_snapshot->>'width', '') ~ '^[0-9]+(\.[0-9]+)?$' THEN (j.document_snapshot->>'width')::double precision
            WHEN COALESCE(p.document->>'width', '') ~ '^[0-9]+(\.[0-9]+)?$' THEN (p.document->>'width')::double precision
            ELSE 0
        END AS w,
        CASE
            WHEN COALESCE(j.document_snapshot->>'height', '') ~ '^[0-9]+(\.[0-9]+)?$' THEN (j.document_snapshot->>'height')::double precision
            WHEN COALESCE(p.document->>'height', '') ~ '^[0-9]+(\.[0-9]+)?$' THEN (p.document->>'height')::double precision
            ELSE 0
        END AS h,
        lower(COALESCE(
            NULLIF(j.document_snapshot->>'aspect_ratio', ''),
            NULLIF(p.document->>'aspect_ratio', ''),
            NULLIF(j.render_options->>'aspect_ratio', ''),
            ''
        )) AS aspect
) dims ON true
WHERE 
j.status = 'queued'
AND j.status <> 'cancelled'
AND COALESCE(j.render_kind, 'export') = 'export'
AND ($1::uuid IS NULL OR j.project_id = $1)
AND ($2::uuid IS NULL OR p.folder_id = $2)
AND ($3::text = '' OR (
    ($3 = 'portrait' AND (
        (dims.w > 0 AND dims.h > dims.w)
        OR (dims.w = 0 AND dims.h = 0 AND dims.aspect IN ('9:16', '9/16'))
    ))
    OR ($3 = 'landscape' AND dims.w > 0 AND dims.h > 0 AND dims.w >= dims.h)
    OR ($3 = '9:16' AND (
        dims.aspect IN ('9:16', '9/16')
        OR (dims.w > 0 AND dims.h > 0 AND abs((dims.h / NULLIF(dims.w, 0)) - (16.0 / 9.0)) <= 0.05)
    ))
))
AND ($4::timestamptz IS NULL OR j.created_at < $4)
AND ($5::uuid IS NULL OR j.id = $5);

-- source: exportCancelUpdateSQL
-- name: ExportCancelUpdate :exec
UPDATE stitch_jobs
SET status = 'cancelled',
    updated_at = NOW(),
    finished_at = NOW(),
    locked_at = NULL,
    locked_by = NULL,
    pid = NULL
WHERE id IN (
    SELECT j.id
    
FROM stitch_jobs j
LEFT JOIN stitch_projects p ON p.id = j.project_id
LEFT JOIN LATERAL (
    SELECT
        CASE
            WHEN COALESCE(j.document_snapshot->>'width', '') ~ '^[0-9]+(\.[0-9]+)?$' THEN (j.document_snapshot->>'width')::double precision
            WHEN COALESCE(p.document->>'width', '') ~ '^[0-9]+(\.[0-9]+)?$' THEN (p.document->>'width')::double precision
            ELSE 0
        END AS w,
        CASE
            WHEN COALESCE(j.document_snapshot->>'height', '') ~ '^[0-9]+(\.[0-9]+)?$' THEN (j.document_snapshot->>'height')::double precision
            WHEN COALESCE(p.document->>'height', '') ~ '^[0-9]+(\.[0-9]+)?$' THEN (p.document->>'height')::double precision
            ELSE 0
        END AS h,
        lower(COALESCE(
            NULLIF(j.document_snapshot->>'aspect_ratio', ''),
            NULLIF(p.document->>'aspect_ratio', ''),
            NULLIF(j.render_options->>'aspect_ratio', ''),
            ''
        )) AS aspect
) dims ON true
WHERE 
j.status = 'queued'
AND j.status <> 'cancelled'
AND COALESCE(j.render_kind, 'export') = 'export'
AND ($1::uuid IS NULL OR j.project_id = $1)
AND ($2::uuid IS NULL OR p.folder_id = $2)
AND ($3::text = '' OR (
    ($3 = 'portrait' AND (
        (dims.w > 0 AND dims.h > dims.w)
        OR (dims.w = 0 AND dims.h = 0 AND dims.aspect IN ('9:16', '9/16'))
    ))
    OR ($3 = 'landscape' AND dims.w > 0 AND dims.h > 0 AND dims.w >= dims.h)
    OR ($3 = '9:16' AND (
        dims.aspect IN ('9:16', '9/16')
        OR (dims.w > 0 AND dims.h > 0 AND abs((dims.h / NULLIF(dims.w, 0)) - (16.0 / 9.0)) <= 0.05)
    ))
))
AND ($4::timestamptz IS NULL OR j.created_at < $4)
AND ($5::uuid IS NULL OR j.id = $5)
)
AND status = 'queued'
AND status <> 'cancelled';

-- source: exportPriorityUpdateSQL
-- name: ExportPriorityUpdate :execrows
UPDATE stitch_jobs
SET priority = $6,
    updated_at = NOW()
WHERE id IN (
    SELECT j.id
    
FROM stitch_jobs j
LEFT JOIN stitch_projects p ON p.id = j.project_id
LEFT JOIN LATERAL (
    SELECT
        CASE
            WHEN COALESCE(j.document_snapshot->>'width', '') ~ '^[0-9]+(\.[0-9]+)?$' THEN (j.document_snapshot->>'width')::double precision
            WHEN COALESCE(p.document->>'width', '') ~ '^[0-9]+(\.[0-9]+)?$' THEN (p.document->>'width')::double precision
            ELSE 0
        END AS w,
        CASE
            WHEN COALESCE(j.document_snapshot->>'height', '') ~ '^[0-9]+(\.[0-9]+)?$' THEN (j.document_snapshot->>'height')::double precision
            WHEN COALESCE(p.document->>'height', '') ~ '^[0-9]+(\.[0-9]+)?$' THEN (p.document->>'height')::double precision
            ELSE 0
        END AS h,
        lower(COALESCE(
            NULLIF(j.document_snapshot->>'aspect_ratio', ''),
            NULLIF(p.document->>'aspect_ratio', ''),
            NULLIF(j.render_options->>'aspect_ratio', ''),
            ''
        )) AS aspect
) dims ON true
WHERE 
j.status = 'queued'
AND j.status <> 'cancelled'
AND COALESCE(j.render_kind, 'export') = 'export'
AND ($1::uuid IS NULL OR j.project_id = $1)
AND ($2::uuid IS NULL OR p.folder_id = $2)
AND ($3::text = '' OR (
    ($3 = 'portrait' AND (
        (dims.w > 0 AND dims.h > dims.w)
        OR (dims.w = 0 AND dims.h = 0 AND dims.aspect IN ('9:16', '9/16'))
    ))
    OR ($3 = 'landscape' AND dims.w > 0 AND dims.h > 0 AND dims.w >= dims.h)
    OR ($3 = '9:16' AND (
        dims.aspect IN ('9:16', '9/16')
        OR (dims.w > 0 AND dims.h > 0 AND abs((dims.h / NULLIF(dims.w, 0)) - (16.0 / 9.0)) <= 0.05)
    ))
))
AND ($4::timestamptz IS NULL OR j.created_at < $4)
AND ($5::uuid IS NULL OR j.id = $5)
)
AND status = 'queued'
AND status <> 'cancelled';

-- source: exportWorkerSelectSQL
-- name: ExportWorkerSelect :one
SELECT paused, concurrency, memory_limit_bytes
FROM export_queue_control
WHERE id = true;

-- source: exportWorkerUpsertSQL
-- name: ExportWorkerUpsert :exec
INSERT INTO export_queue_control (id, paused, concurrency, memory_limit_bytes)
VALUES (true, $1, $2, $3)
ON CONFLICT (id) DO UPDATE
SET paused = EXCLUDED.paused,
    concurrency = EXCLUDED.concurrency,
    memory_limit_bytes = EXCLUDED.memory_limit_bytes,
    updated_at = now();

-- source: exportQueueStatusSQL
-- name: ExportQueueStatus :one
SELECT
    COALESCE((SELECT paused FROM export_queue_control WHERE id = true), false),
    COALESCE((SELECT concurrency FROM export_queue_control WHERE id = true), 0),
    COALESCE((SELECT memory_limit_bytes FROM export_queue_control WHERE id = true), 0),
    (SELECT COUNT(*) FROM stitch_jobs WHERE status = 'queued' AND status <> 'cancelled' AND COALESCE(render_kind, 'export') = 'export'),
    (SELECT COUNT(*) FROM stitch_jobs WHERE status = 'processing' AND status <> 'cancelled' AND COALESCE(render_kind, 'export') = 'export');
