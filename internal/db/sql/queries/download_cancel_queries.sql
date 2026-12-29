-- RequestDownloadCancellation makes cancellation durable before signaling the worker.
-- A kept partial capture remains controlled by the separate stop-and-keep flow.
-- name: RequestDownloadCancellation :execrows
UPDATE download_jobs
SET status = 'cancelled',
    last_error = 'Cancelled by user; temporary spool cleanup pending until the worker stops',
    finished_at = NOW(),
    cancelled_worker_active = (status = 'processing'),
    cancelled_cleanup_at = NULL,
    process_pid = CASE WHEN status = 'queued' THEN NULL ELSE process_pid END,
    updated_at = NOW()
WHERE id = sqlc.arg(id)
  AND status IN ('queued', 'processing')
  AND finish_partial = FALSE;

-- GetDownloadJobStatus reads the durable cancellation state for a running worker.
-- name: GetDownloadJobStatus :one
SELECT status
FROM download_jobs
WHERE id = sqlc.arg(id);

-- ListCancelledDownloadsForCleanup returns canceled jobs whose job-owned spool cleanup is incomplete.
-- Active processing rows are cleaned only when no persisted downloader PID remains alive.
-- name: ListCancelledDownloadsForCleanup :many
SELECT id, cancelled_worker_active, process_pid
FROM download_jobs
WHERE status = 'cancelled' AND cancelled_cleanup_at IS NULL
ORDER BY cancelled_worker_active, updated_at, id
LIMIT 500;

-- MarkCancelledDownloadSpoolCleaned records completed cleanup after the worker has stopped.
-- name: MarkCancelledDownloadSpoolCleaned :exec
UPDATE download_jobs
SET cancelled_cleanup_at = NOW(),
    cancelled_worker_active = FALSE,
    process_pid = NULL,
    last_error = 'Cancelled by user',
    updated_at = NOW()
WHERE id = sqlc.arg(id)
  AND status = 'cancelled'
  AND cancelled_cleanup_at IS NULL;

-- MarkCancelledDownloadSpoolRetained gives an operator the specific reason cleanup was deferred.
-- name: MarkCancelledDownloadSpoolRetained :exec
UPDATE download_jobs
SET last_error = sqlc.arg(reason),
    updated_at = NOW()
WHERE id = sqlc.arg(id)
  AND status = 'cancelled'
  AND cancelled_cleanup_at IS NULL;
