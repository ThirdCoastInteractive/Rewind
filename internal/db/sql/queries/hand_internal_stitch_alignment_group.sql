-- Queries moved out of internal/stitch/alignment_group.go.
-- The SQL text matches the previous Go statement.

-- source: inline:completeCaptionAlignmentGroup
-- name: AlignmentGroupCompleteCaptionAlignmentGroup :exec
UPDATE stitch_alignment_jobs SET status='completed',result=$4,error='',locked_by='',updated_at=now() WHERE project_id=$1 AND caption_id=$2 AND alignment_key=$3;

-- source: inline:failCaptionAlignmentGroup
-- name: AlignmentGroupFailCaptionAlignmentGroup :exec
UPDATE stitch_alignment_jobs SET status='error',result=$4,error=$5,locked_by='',updated_at=now() WHERE project_id=$1 AND caption_id=$2 AND alignment_key=$3 AND status IN ('pending','processing');
