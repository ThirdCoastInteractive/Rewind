-- Queries moved out of internal/stitch/censor_alignment.go.
-- The SQL text matches the previous Go statement.

-- source: inline:AlignExportCensorCues
-- name: CensorAlignmentAlignExportCensorCues :execrows
UPDATE video_transcripts SET cues=$2::jsonb, updated_at=now() WHERE id=$1 AND cues=$3::jsonb;

-- source: inline:AlignExportCensorCues
-- name: CensorAlignmentAlignExportCensorCues2 :one
SELECT cues FROM video_transcripts WHERE id=$1;
