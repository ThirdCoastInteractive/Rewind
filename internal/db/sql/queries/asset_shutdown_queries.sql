-- RequeueInterruptedAssetJob releases only the claim interrupted by this worker.
-- A fresh started_at per claim prevents an old worker from releasing a replacement
-- claim, including one whose attempt number was refunded by graceful shutdown.
-- name: RequeueInterruptedAssetJob :execrows
UPDATE ingest_jobs
SET status = 'queued',
    attempts = GREATEST(attempts - 1, 0),
    started_at = NULL,
    finished_at = NULL,
    last_error = 'asset generation interrupted by service shutdown; resuming saved work',
    updated_at = NOW()
WHERE id = sqlc.arg(id)
  AND status = 'processing'
  AND started_at = sqlc.arg(claim_started_at);
