-- Queries moved out of internal/stitch/alignment_worker.go.
-- The SQL text matches the previous Go statement.

-- source: inline:ClaimAlignment
-- name: AlignmentWorkerClaimAlignment :one
WITH expired AS (UPDATE stitch_alignment_jobs SET status='pending',locked_by='',updated_at=now() WHERE status='processing' AND updated_at < now()-interval '10 minutes' RETURNING id), next AS (SELECT id FROM stitch_alignment_jobs WHERE status='pending' ORDER BY created_at FOR UPDATE SKIP LOCKED LIMIT 1) UPDATE stitch_alignment_jobs j SET status='processing',locked_by=$1,updated_at=now() WHERE j.id=(SELECT id FROM next) RETURNING j.id,j.caption_id,j.status,j.language,j.model_version,j.alignment_key,j.owner_id::text,j.project_id::text,j.text,j.source_video_id,j.source_start_us,j.source_end_us,j.start_us,j.end_us,j.result;

-- source: inline:FinishAlignmentJob
-- name: AlignmentWorkerFinishAlignmentJob :exec
UPDATE stitch_alignment_jobs SET status=$2,result=$3,error=$4,locked_by='',updated_at=now() WHERE id=$1 AND status='processing';
