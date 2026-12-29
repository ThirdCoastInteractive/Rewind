-- +goose Up
ALTER TABLE stitch_jobs
    ADD COLUMN queue_pos double precision,
    ADD COLUMN stage text,
    ADD COLUMN progress_out_us bigint NOT NULL DEFAULT 0,
    ADD COLUMN progress_speed real,
    ADD COLUMN last_progress_at timestamptz,
    ADD COLUMN poster_path text,
    ADD COLUMN cancel_requested_at timestamptz,
    ADD COLUMN loudness_lufs real,
    ADD COLUMN log_tail text;

CREATE INDEX idx_stitch_jobs_queue_position ON stitch_jobs (priority, queue_pos, created_at) WHERE status='queued';
CREATE TABLE stitch_job_events (
    id bigserial PRIMARY KEY,
    job_id uuid REFERENCES stitch_jobs(id) ON DELETE SET NULL,
    at timestamptz NOT NULL DEFAULT now(),
    kind text NOT NULL,
    detail text NOT NULL DEFAULT '',
    before_value jsonb,
    after_value jsonb,
    author_kind text NOT NULL DEFAULT 'system',
    author_id text,
    author_name text,
    operation_id uuid NOT NULL DEFAULT gen_random_uuid(),
    undo_of_event_id bigint REFERENCES stitch_job_events(id)
);
CREATE INDEX idx_stitch_job_events_job ON stitch_job_events(job_id, at, id);
CREATE UNIQUE INDEX idx_stitch_job_events_undo_once ON stitch_job_events(undo_of_event_id) WHERE undo_of_event_id IS NOT NULL;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION notify_stitch_queue_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_notify('stitch_jobs', NEW.id::text);
    PERFORM pg_notify('stitch_jobs_changed', NEW.id::text);
    RETURN NEW;
END;
$$;
CREATE TRIGGER stitch_jobs_queue_notify AFTER UPDATE OF status, priority, queue_pos, progress_pct, stage, progress_out_us, progress_speed, last_progress_at, poster_path, log_tail ON stitch_jobs FOR EACH ROW EXECUTE FUNCTION notify_stitch_queue_change();
-- +goose StatementEnd
-- +goose Down
DROP TRIGGER IF EXISTS stitch_jobs_queue_notify ON stitch_jobs;
DROP FUNCTION IF EXISTS notify_stitch_queue_change();

DROP TABLE IF EXISTS stitch_job_events;
DROP INDEX IF EXISTS idx_stitch_jobs_queue_position;
ALTER TABLE stitch_jobs DROP COLUMN IF EXISTS log_tail;
ALTER TABLE stitch_jobs DROP COLUMN IF EXISTS loudness_lufs;
ALTER TABLE stitch_jobs DROP COLUMN IF EXISTS cancel_requested_at;
ALTER TABLE stitch_jobs DROP COLUMN IF EXISTS poster_path;
ALTER TABLE stitch_jobs DROP COLUMN IF EXISTS last_progress_at;
ALTER TABLE stitch_jobs DROP COLUMN IF EXISTS progress_speed;
ALTER TABLE stitch_jobs DROP COLUMN IF EXISTS progress_out_us;
ALTER TABLE stitch_jobs DROP COLUMN IF EXISTS stage;
ALTER TABLE stitch_jobs DROP COLUMN IF EXISTS queue_pos;
