-- Queries moved out of pkg/archive/blobkey.go.
-- The SQL text matches the previous Go statement.

-- source: inline:VideoBlobKey
-- name: BlobkeyVideoBlobKey :one
SELECT video_path FROM videos WHERE id = $1;
