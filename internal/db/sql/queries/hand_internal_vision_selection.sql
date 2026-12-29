-- Queries moved out of internal/vision/selection.go.
-- The SQL text matches the previous Go statement.

-- source: inline:SelectFaceIndex
-- name: SelectionSelectFaceIndex :one
SELECT EXISTS(SELECT 1 FROM face_index_sets WHERE video_id=$1 AND model_id=$2 AND asset_fingerprint=$3 AND active AND status='succeeded');

-- source: inline:SelectFaceIndex
-- name: SelectionSelectFaceIndex2 :one
SELECT EXISTS(SELECT 1 FROM ml_jobs WHERE video_id=$1 AND kind='face_index' AND transcript_hash=$2 AND model_digest=$3 AND prompt_version='samples-5s-v1' AND status IN ('queued','processing','retry_wait','waiting_model','waiting_assets'));
