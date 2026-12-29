-- Queries moved out of internal/db/download_display.go.
-- The SQL text matches the previous Go statement.

-- source: inline:GetDownloadJobDisplay
-- name: DownloadDisplayGetDownloadJobDisplay :one
SELECT status, attempts, started_at, finished_at, updated_at, last_error
		FROM ingest_jobs WHERE download_job_id=$1 ORDER BY created_at DESC, id DESC LIMIT 1;
