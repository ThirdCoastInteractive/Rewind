-- Queries moved out of cmd/repair-publish/main.go.
-- The SQL text matches the previous Go statement.

-- source: snapshotSQL
-- name: RepairPublishVideoSnapshot :one
SELECT json_build_object('id',id,'video_path',video_path,'duration_seconds',duration_seconds,'file_hash',file_hash,'file_size',file_size,'playable_through',playable_through,'ingest_open',ingest_open,'updated_at',updated_at,'assets_status',assets_status)::text
FROM videos
WHERE id = sqlc.arg(video_id)
FOR UPDATE;
