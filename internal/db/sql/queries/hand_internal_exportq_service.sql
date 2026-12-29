-- Queries moved out of internal/exportq/service.go.
-- The SQL text matches the previous Go statement.

-- source: inline:List
-- name: ServiceList :one
SELECT COALESCE(MAX(id),0) FROM stitch_job_events WHERE kind IN ('reorder','priority','undo');

-- source: inline:queueProjection
-- name: ServiceQueueProjection :many
SELECT j.id::text FROM stitch_jobs j WHERE j.status='queued' ORDER BY j.priority ASC,j.queue_pos ASC NULLS LAST,CASE WHEN COALESCE(j.render_kind,'export')='export' THEN 0 ELSE 1 END,CASE WHEN j.is_short THEN 0 ELSE 1 END,j.created_at ASC,j.id ASC;

-- source: inline:queueProjection
-- name: ServiceQueueProjection2 :one
SELECT count(*) FROM stitch_jobs WHERE status IN ('queued','processing');

-- source: inline:queueProjection
-- name: ServiceQueueProjection3 :one
SELECT paused,concurrency FROM export_queue_control WHERE id=true;

-- source: inline:event
-- name: ServiceEvent :one
SELECT COALESCE(NULLIF(current_setting('exportq.operation_id',true),''),gen_random_uuid()::text);

-- source: inline:event
-- name: ServiceEvent2 :one
SELECT set_config('exportq.operation_id',$1,true);

-- source: inline:event
-- name: ServiceEvent3 :one
INSERT INTO stitch_job_events(job_id,kind,detail,before_value,after_value,author_kind,author_id,author_name,operation_id) VALUES(NULLIF($1::text,'')::uuid,$2,$3,NULLIF($4::text,'null')::jsonb,NULLIF($5::text,'null')::jsonb,$6,$7,$8,$9) RETURNING id;

-- source: inline:Detail
-- name: ServiceDetail :many
SELECT id,job_id::text,at,kind,detail,before_value,after_value,author_kind,author_id,author_name FROM stitch_job_events WHERE job_id=$1 ORDER BY at,id;

-- source: inline:mutate
-- name: ServiceMutate :one
SELECT created_by::text FROM stitch_jobs WHERE id=$1::uuid FOR UPDATE;

-- source: inline:Cancel
-- name: ServiceCancel :execrows
UPDATE stitch_jobs SET status='cancelled',cancel_requested_at=CASE WHEN status='processing' THEN now() ELSE NULL END,finished_at=CASE WHEN status='queued' THEN now() ELSE NULL END,locked_at=CASE WHEN status='queued' THEN NULL ELSE locked_at END,locked_by=CASE WHEN status='queued' THEN NULL ELSE locked_by END,updated_at=now() WHERE id=$1 AND status IN ('queued','processing');

-- The worker increments attempts when it claims a render. Requeueing alone consumes none.
-- name: ServiceRetry :execrows
UPDATE stitch_jobs SET status='queued',file_path='',size_bytes=0,locked_at=NULL,locked_by=NULL,pid=NULL,progress_pct=0,progress_out_us=0,progress_speed=NULL,stage='',last_progress_at=NULL,started_at=NULL,finished_at=NULL,last_error=NULL,cancel_requested_at=NULL,loudness_lufs=NULL,log_tail='',poster_path=NULL,updated_at=now() WHERE id=$1 AND status IN ('error','cancelled') AND pid IS NULL AND locked_at IS NULL;

-- source: inline:positionsForIDs
-- name: ServicePositionsForIDs :many
SELECT id::text,priority,queue_pos FROM stitch_jobs WHERE status='queued' ORDER BY priority,queue_pos NULLS LAST,CASE WHEN COALESCE(render_kind,'export')='export' THEN 0 ELSE 1 END,CASE WHEN is_short THEN 0 ELSE 1 END,created_at,id;

-- source: inline:Reorder
-- name: ServiceReorder :one
SELECT id FROM export_queue_control WHERE id=true FOR UPDATE;

-- source: inline:Reorder
-- name: ServiceReorder2 :many
SELECT id::text,priority,queue_pos,COALESCE(render_kind,'export'),is_short,created_at FROM stitch_jobs WHERE status='queued' ORDER BY priority,queue_pos NULLS LAST,CASE WHEN COALESCE(render_kind,'export')='export' THEN 0 ELSE 1 END,CASE WHEN is_short THEN 0 ELSE 1 END,created_at,id FOR UPDATE;

-- source: inline:Reorder
-- name: ServiceReorder3 :one
SELECT created_by::text FROM stitch_jobs WHERE id=$1;

-- source: inline:Reorder
-- name: ServiceReorder4 :exec
UPDATE stitch_jobs SET queue_pos=$1 WHERE id=$2;

-- source: inline:Reorder
-- name: ServiceReorder5 :exec
UPDATE stitch_jobs SET priority=$1,queue_pos=$2,updated_at=now() WHERE id=$3 AND status='queued';

-- source: inline:Reorder
-- name: ServiceReorder6 :one
SELECT id FROM stitch_job_events WHERE operation_id=current_setting('exportq.operation_id')::uuid ORDER BY id DESC LIMIT 1;

-- source: inline:RecentEvents
-- name: ServiceRecentEvents :many
SELECT e.id, COALESCE(e.job_id::text, '') AS job_id, e.at, e.kind, e.detail, e.before_value, e.after_value, e.author_kind, e.author_id, e.author_name FROM stitch_job_events e LEFT JOIN stitch_jobs j ON j.id = e.job_id WHERE e.job_id IS NULL OR $1 OR j.created_by = $2 ORDER BY e.at DESC, e.id DESC LIMIT $3;

-- source: inline:Undo
-- name: ServiceUndo :one
SELECT id FROM export_queue_control WHERE id=true FOR UPDATE;

-- source: inline:Undo
-- name: ServiceUndo2 :many
SELECT id FROM stitch_jobs WHERE status='queued' ORDER BY priority,queue_pos NULLS LAST,CASE WHEN COALESCE(render_kind,'export')='export' THEN 0 ELSE 1 END,CASE WHEN is_short THEN 0 ELSE 1 END,created_at,id FOR UPDATE;

-- source: inline:Undo
-- name: ServiceUndo3 :many
SELECT job_id::text,before_value,after_value FROM stitch_job_events WHERE operation_id=$1 AND kind=$2 ORDER BY id FOR UPDATE;

-- source: inline:ensurePositionAvailable
-- name: ServiceEnsurePositionAvailable :one
SELECT EXISTS(SELECT 1 FROM stitch_jobs WHERE status='queued' AND priority=$1 AND queue_pos=$2 AND id::text <> ALL($3::text[]));
