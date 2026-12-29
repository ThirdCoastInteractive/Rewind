-- +goose Up
-- Authorizing a stale upload used to refresh updated_at while leaving it
-- uploading. No transfer owns these rows: an actual claim consumes permission.
-- Restore their recovery state without consuming permission or starting uploads.
UPDATE youtube_uploads
SET status = 'unknown'
WHERE status = 'uploading'
  AND reconcile_authorized_at IS NOT NULL
  AND reconcile_consumed_at IS NULL;

-- +goose Down
-- Data repair is intentionally retained: unknown accurately describes the
-- unconfirmed remote outcome, including on older application versions.
SELECT 1;
