-- Queries moved out of internal/exportq/delete.go.
-- The SQL text matches the previous Go statement.

-- source: inline:Delete
-- name: DeleteDelete :one
SELECT status::text, COALESCE(file_path,''), COALESCE(poster_path,''), COALESCE(size_bytes,0) FROM stitch_jobs WHERE id=$1::uuid FOR UPDATE;

-- source: inline:Delete
-- name: DeleteDelete2 :execrows
DELETE FROM stitch_jobs WHERE id=$1::uuid;
