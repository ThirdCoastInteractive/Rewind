-- Only a graceful encoder shutdown can refund an interrupted preflight.
-- Never take over an active render or change a held, replaced or cancelled job.
-- name: ReleaseInterruptedPreflight :execrows
UPDATE stitch_jobs
SET status = 'queued', locked_by = NULL, locked_at = NULL, pid = NULL,
    stage = '', attempts = greatest(attempts - 1, 0), updated_at = now()
WHERE id = sqlc.arg(id) AND locked_by = sqlc.arg(locked_by)
  AND status = 'processing' AND stage = 'preparing'
  AND COALESCE(render_kind, 'export') = 'export'
  AND cancel_requested_at IS NULL AND superseded_at IS NULL
  AND COALESCE(hold_reason, '') = '' AND depends_on IS NULL;
