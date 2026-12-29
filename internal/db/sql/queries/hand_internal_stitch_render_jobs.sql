-- Queries moved out of internal/stitch/render_jobs.go.
-- The SQL text matches the previous Go statement.

-- source: inline:RenderJobRevisionByOperationKey
-- name: RenderJobsRenderJobRevisionByOperationKey :one
SELECT project_revision FROM stitch_jobs WHERE project_id=$1 AND render_kind='export' AND export_operation_key=$2;

-- source: inline:queueRender
-- name: RenderJobsQueueRender :one
SELECT id,project_revision,render_kind,status,document_snapshot,render_request_hash,render_options,COALESCE(file_path,''),superseded_at IS NOT NULL FROM stitch_jobs WHERE project_id=$1 AND export_operation_key=$2;

-- source: inline:queueRender
-- name: RenderJobsQueueRender2 :one
SELECT pg_advisory_xact_lock(hashtextextended($1, 0));

-- source: inline:queueRender
-- name: RenderJobsQueueRender3 :one
SELECT id,project_revision,render_kind,status,document_snapshot,render_request_hash,render_options,COALESCE(file_path,''),superseded_at IS NOT NULL FROM stitch_jobs WHERE project_id=$1 AND export_operation_key=$2;

-- source: inline:queueRender
-- name: RenderJobsQueueRender4 :one
SELECT id,project_revision,render_kind,status,document_snapshot,render_request_hash,render_options FROM stitch_jobs WHERE project_id=$1 AND render_kind=$2 AND render_request_hash=$3 AND status IN ('queued','processing') ORDER BY created_at ASC LIMIT 1 FOR UPDATE;

-- source: inline:queueRender
-- name: RenderJobsQueueRender5 :one
INSERT INTO stitch_jobs(created_by,title,format,quality,segments,global_filters,project_id,export_operation_key,render_kind,project_revision,document_snapshot,render_options,render_request_hash,range_start_us,range_end_us,frame_time_us,output_settings_hash) VALUES($1,$2,$3,$4,$5,'[]',$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,NULLIF($16,'')) RETURNING id,status;

-- source: inline:ListRenderJobs
-- name: RenderJobsListRenderJobs :many
SELECT id FROM stitch_jobs WHERE project_id=$1 AND created_by=$2 ORDER BY created_at DESC LIMIT 20;

-- source: inline:GetRenderJob
-- name: RenderJobsGetRenderJob :one
SELECT id,project_id,project_revision,COALESCE(render_kind, 'export'),status,document_snapshot,format,quality,COALESCE(render_options, '{}'::jsonb),render_request_hash,file_path,progress_pct,last_error,superseded_at IS NOT NULL,loudness_lufs FROM stitch_jobs WHERE id=$1 AND created_by=$2;
