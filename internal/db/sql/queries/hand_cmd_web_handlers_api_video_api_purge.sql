-- Queries moved out of cmd/web/handlers/api/video_api/purge.go.
-- The SQL text matches the previous Go statement.

-- source: inline:clipExportPathsForVideo
-- name: PurgeClipExportPathsForVideo :many
SELECT ce.file_path FROM clip_exports ce JOIN clips c ON c.id = ce.clip_id WHERE c.video_id = $1 AND ce.file_path <> '';
