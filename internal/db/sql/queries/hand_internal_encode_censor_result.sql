-- Queries moved out of internal/encode/censor_result.go.
-- The SQL text matches the previous Go statement.

-- source: saveCensorResultSQL
-- name: SaveCensorResult :exec
UPDATE stitch_jobs SET censor_result = $2::jsonb WHERE id = $1;
