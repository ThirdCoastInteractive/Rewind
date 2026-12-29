-- +goose Up
ALTER TABLE calendar_items
  ADD COLUMN auto_publish_export_id uuid,
  ADD COLUMN auto_publish_version integer,
  ADD COLUMN auto_publish_attempts integer NOT NULL DEFAULT 0,
  ADD COLUMN auto_publish_retry_at timestamptz,
  ADD COLUMN auto_publish_error text NOT NULL DEFAULT '';

ALTER TABLE youtube_uploads ADD COLUMN readback_account_id uuid;

-- +goose Down
ALTER TABLE youtube_uploads DROP COLUMN readback_account_id;

ALTER TABLE calendar_items
  DROP COLUMN auto_publish_error,
  DROP COLUMN auto_publish_retry_at,
  DROP COLUMN auto_publish_attempts,
  DROP COLUMN auto_publish_version,
  DROP COLUMN auto_publish_export_id;
