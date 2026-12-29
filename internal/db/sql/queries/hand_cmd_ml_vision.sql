-- Queries moved out of cmd/ml/vision.go.
-- The SQL text matches the previous Go statement.

-- source: recentVisualCandidateSQL
-- name: RecentVisualCandidate :many
SELECT v.id
FROM videos v
LEFT JOIN vision_asset_checks a ON a.video_id = v.id AND a.kind = 'visual_index'
WHERE v.media = 'file'
  AND v.duration_seconds > 0
  AND (a.checked_at IS NULL OR a.checked_at < now() - interval '1 hour')
  AND (
    v.created_at > now() - interval '7 days'
    OR NOT EXISTS (SELECT 1 FROM visual_index_sets s WHERE s.video_id = v.id)
  )
ORDER BY a.checked_at NULLS FIRST, v.created_at DESC
LIMIT 50;

-- source: inline:enqueueSelectedFaceIndexes
-- name: VisionEnqueueSelectedFaceIndexes :one
SELECT s.model_id,COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid) FROM face_index_sets s JOIN videos v ON v.id=s.video_id WHERE s.video_id=$1 AND s.active AND s.status='succeeded' ORDER BY s.updated_at DESC LIMIT 1;
