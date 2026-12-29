-- Queries moved out of internal/vision/face_index.go.
-- The SQL text matches the previous Go statement.

-- source: inline:videoTenant
-- name: FaceIndexVideoTenant :one
SELECT COALESCE(tenant_id, '00000000-0000-0000-0000-000000000000'::uuid) FROM videos WHERE id=$1;
