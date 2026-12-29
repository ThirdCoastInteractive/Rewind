-- Queries moved out of internal/stitch/alignment_apply.go.
-- The SQL text matches the previous Go statement.

-- source: inline:applyAlignmentResultOnce
-- name: AlignmentApplyApplyAlignmentResultOnce :one
SELECT e.id,e.revision,e.after_document,e.changed_ids FROM stitch_edits e WHERE e.project_id=$1 AND e.operation_key=$2;

-- source: inline:applyAlignmentResultOnce
-- name: AlignmentApplyApplyAlignmentResultOnce2 :exec
UPDATE stitch_alignment_jobs SET status='stale',result=$2,error='caption missing' WHERE id=$1;

-- source: inline:applyAlignmentResultOnce
-- name: AlignmentApplyApplyAlignmentResultOnce3 :exec
UPDATE stitch_alignment_jobs SET status='stale',result=$2,error='caption changed' WHERE id=$1;

-- source: inline:applyAlignmentResultOnce
-- name: AlignmentApplyApplyAlignmentResultOnce4 :exec
UPDATE stitch_alignment_jobs SET result=$2 WHERE id=$1;

-- source: inline:applyAlignmentResultOnce
-- name: AlignmentApplyApplyAlignmentResultOnce5 :exec
UPDATE stitch_alignment_jobs SET status=$2,error=$3 WHERE id=$1;

-- source: inline:applyAlignmentResultOnce
-- name: AlignmentApplyApplyAlignmentResultOnce6 :exec
UPDATE stitch_alignment_jobs SET status='completed',updated_at=now() WHERE id=$1;
