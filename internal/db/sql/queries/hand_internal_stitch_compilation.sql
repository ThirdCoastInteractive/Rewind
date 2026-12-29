-- Queries moved out of internal/stitch/compilation.go.
-- The SQL text matches the previous Go statement.

-- source: inline:QueueCompilationRender
-- name: CompilationQueueCompilationRender :one
SELECT document,revision,title FROM stitch_projects WHERE id=$1 AND created_by=$2 FOR UPDATE;

-- source: inline:QueueCompilationRender
-- name: CompilationQueueCompilationRender2 :one
SELECT id,render_request_hash FROM stitch_jobs WHERE project_id=$1 AND export_operation_key=$2;

-- source: inline:QueueCompilationRender
-- name: CompilationQueueCompilationRender3 :one
SELECT id FROM stitch_jobs WHERE project_id=$1 AND title=$2 AND COALESCE(render_kind,'export')='export' AND status IN ('queued','processing') ORDER BY created_at ASC LIMIT 1 FOR UPDATE;

-- source: inline:QueueCompilationRender
-- name: CompilationQueueCompilationRender4 :one
INSERT INTO stitch_jobs(created_by,title,format,quality,segments,global_filters,project_id,export_operation_key,render_kind,project_revision,document_snapshot,render_options,render_request_hash) VALUES($1,$2,'mp4','high','[]','[]',$3,$4,'export',$5,$6,$7,$8) RETURNING id;

-- source: inline:QueueCompilationRender
-- name: CompilationQueueCompilationRender5 :one
SELECT pg_notify('stitch_jobs_changed',$1);

-- source: inline:InitializeFromLegacy
-- name: CompilationInitializeFromLegacy :one
SELECT document, editor_enabled FROM stitch_projects WHERE id=$1 AND created_by=$2 FOR UPDATE;

-- source: inline:InitializeFromLegacy
-- name: CompilationInitializeFromLegacy2 :exec
UPDATE stitch_projects SET title=$3, format=$4, quality=$5, segments=$6, global_filters=$7, document=$8, legacy_snapshot=COALESCE(legacy_snapshot,$9), document_version=1, editor_enabled=true, updated_at=now() WHERE id=$1 AND created_by=$2;
