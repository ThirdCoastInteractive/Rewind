-- +goose Up
ALTER TYPE job_status ADD VALUE IF NOT EXISTS 'cancelled';
ALTER TABLE download_jobs
    ADD COLUMN cancelled_cleanup_at TIMESTAMPTZ,
    ADD COLUMN cancelled_worker_active BOOLEAN NOT NULL DEFAULT FALSE;

-- +goose StatementBegin
CREATE FUNCTION notify_cancelled_download_job() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.status::text = 'cancelled' AND OLD.status IS DISTINCT FROM NEW.status THEN
        PERFORM pg_notify('download_job_cancelled', NEW.id::text);
    END IF;
    RETURN NULL;
END $$;
-- +goose StatementEnd
CREATE TRIGGER download_job_cancelled_notify
AFTER UPDATE OF status ON download_jobs
FOR EACH ROW EXECUTE FUNCTION notify_cancelled_download_job();

-- +goose Down
DROP TRIGGER IF EXISTS download_job_cancelled_notify ON download_jobs;
DROP FUNCTION IF EXISTS notify_cancelled_download_job();
ALTER TABLE download_jobs
    DROP COLUMN IF EXISTS cancelled_worker_active,
    DROP COLUMN IF EXISTS cancelled_cleanup_at;
-- PostgreSQL does not support removing a value from an enum in place.
-- Keep the additive value so rolling a later migration back cannot corrupt
-- existing job rows; application code stops writing it when this migration is
-- reverted.
