-- name: InsertYtdlpLog :exec
INSERT INTO ytdlp_logs (job_id, stream, message)
VALUES (sqlc.arg(job_id), sqlc.arg(stream), sqlc.arg(message));

-- name: GetYtdlpLogsForJob :many
SELECT id, job_id, stream, message, created_at
FROM ytdlp_logs
WHERE job_id = sqlc.arg(job_id)
ORDER BY created_at ASC, id ASC;

-- GetYtdlpLogsForJobSince returns lines after after_id. The job page shows the
-- newest lines first, then opens this stream. Starting at zero replays the
-- download and makes a finished video look like it started over.
-- name: GetYtdlpLogsForJobSince :many
SELECT id, job_id, stream, message, created_at
FROM ytdlp_logs
WHERE job_id = sqlc.arg(job_id) AND id > sqlc.arg(after_id)
ORDER BY id ASC
LIMIT sqlc.arg(batch_size);

-- name: GetYtdlpLogsForJobPaginated :many
SELECT id, job_id, stream, message, created_at
FROM ytdlp_logs
WHERE job_id = sqlc.arg(job_id) AND id < sqlc.arg(before_id)
ORDER BY id DESC
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: CountYtdlpLogsForJob :one
SELECT COUNT(*) FROM ytdlp_logs WHERE job_id = sqlc.arg(job_id);
