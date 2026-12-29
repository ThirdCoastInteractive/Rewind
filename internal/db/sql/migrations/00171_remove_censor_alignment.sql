-- +goose Up
-- Stop censored exports that were waiting for forced alignment with an explicit
-- explanation. Existing word timings in transcript rows remain untouched.
UPDATE stitch_jobs
SET status = 'error',
    last_error = 'censor: source video has no word timings; re-transcribe it; export not rendered',
    finished_at = COALESCE(finished_at, now()),
    updated_at = now()
WHERE status::text = 'waiting_alignment';
UPDATE compose_jobs
SET status = 'error',
    last_error = 'censor: source video has no word timings; re-transcribe it; export not rendered',
    finished_at = COALESCE(finished_at, now())
WHERE status::text = 'waiting_alignment';
UPDATE clip_exports
SET status = 'error',
    last_error = 'censor: source video has no word timings; re-transcribe it; export not rendered',
    updated_at = now()
WHERE status::text = 'waiting_alignment';

-- Queued alignment jobs are obsolete. Remove only queue records; transcript
-- rows (including any timings already written) are retained.
DELETE FROM ml_jobs WHERE kind = 'censor_align';

ALTER TABLE ml_jobs DROP CONSTRAINT IF EXISTS ml_jobs_kind_check;
ALTER TABLE ml_jobs ADD CONSTRAINT ml_jobs_kind_check CHECK (
    kind IN ('transcribe','refine_boundaries','context_windows','visual_index','face_index',
             'comment_classify','speech_tone','diarize','audio_events','clip_judgment','voice_match')
);

DROP TABLE IF EXISTS censor_align_cues;

-- PostgreSQL enums cannot drop a value in place. Rebuild the type used by
-- clip_exports and stitch_jobs so fresh installs and upgrades have the same
-- status set across clip, Stitch, and Compose exports.
DROP INDEX IF EXISTS idx_clip_exports_queue;
DROP INDEX IF EXISTS idx_stitch_jobs_queue;
DROP INDEX IF EXISTS idx_stitch_jobs_queue_priority;
DROP INDEX IF EXISTS idx_stitch_jobs_queue_position;
DROP INDEX IF EXISTS idx_compose_jobs_status;
-- PostgreSQL will not change the type of a column referenced by a trigger's
-- UPDATE OF list. The queue trigger's function is type-agnostic and remains.
DROP TRIGGER IF EXISTS stitch_jobs_queue_notify ON stitch_jobs;
ALTER TABLE clip_exports ALTER COLUMN status DROP DEFAULT;
ALTER TABLE stitch_jobs ALTER COLUMN status DROP DEFAULT;
ALTER TABLE compose_jobs ALTER COLUMN status DROP DEFAULT;
CREATE TYPE export_status_without_alignment AS ENUM ('queued', 'processing', 'ready', 'error', 'cancelled');
ALTER TABLE clip_exports ALTER COLUMN status TYPE export_status_without_alignment USING status::text::export_status_without_alignment;
ALTER TABLE stitch_jobs ALTER COLUMN status TYPE export_status_without_alignment USING status::text::export_status_without_alignment;
ALTER TABLE compose_jobs ALTER COLUMN status TYPE export_status_without_alignment USING status::text::export_status_without_alignment;
DROP TYPE export_status;
ALTER TYPE export_status_without_alignment RENAME TO export_status;
ALTER TABLE clip_exports ALTER COLUMN status SET DEFAULT 'processing';
ALTER TABLE stitch_jobs ALTER COLUMN status SET DEFAULT 'queued';
ALTER TABLE compose_jobs ALTER COLUMN status SET DEFAULT 'queued';
CREATE INDEX idx_clip_exports_queue ON clip_exports(status, created_at)
    WHERE status IN ('queued', 'processing');
CREATE INDEX idx_stitch_jobs_queue ON stitch_jobs(status, created_at)
    WHERE status IN ('queued', 'processing');
CREATE INDEX idx_stitch_jobs_queue_priority ON stitch_jobs(priority, created_at)
    WHERE status = 'queued';
CREATE INDEX idx_stitch_jobs_queue_position ON stitch_jobs(priority, queue_pos, created_at)
    WHERE status = 'queued';
CREATE INDEX idx_compose_jobs_status ON compose_jobs(status);
CREATE TRIGGER stitch_jobs_queue_notify AFTER UPDATE OF status, priority, queue_pos, progress_pct, stage, progress_out_us, progress_speed, last_progress_at, poster_path, log_tail ON stitch_jobs FOR EACH ROW EXECUTE FUNCTION notify_stitch_queue_change();

-- +goose Down
-- Reintroduce the legacy enum value. Failed waiting exports remain failed; the
-- migration does not attempt to resume jobs without word timing data.
DROP INDEX IF EXISTS idx_clip_exports_queue;
DROP INDEX IF EXISTS idx_stitch_jobs_queue;
DROP INDEX IF EXISTS idx_stitch_jobs_queue_priority;
DROP INDEX IF EXISTS idx_stitch_jobs_queue_position;
DROP INDEX IF EXISTS idx_compose_jobs_status;
DROP TRIGGER IF EXISTS stitch_jobs_queue_notify ON stitch_jobs;
ALTER TABLE clip_exports ALTER COLUMN status DROP DEFAULT;
ALTER TABLE stitch_jobs ALTER COLUMN status DROP DEFAULT;
ALTER TABLE compose_jobs ALTER COLUMN status DROP DEFAULT;
CREATE TYPE export_status_with_alignment AS ENUM ('queued', 'processing', 'ready', 'error', 'cancelled', 'waiting_alignment');
ALTER TABLE clip_exports ALTER COLUMN status TYPE export_status_with_alignment USING status::text::export_status_with_alignment;
ALTER TABLE stitch_jobs ALTER COLUMN status TYPE export_status_with_alignment USING status::text::export_status_with_alignment;
ALTER TABLE compose_jobs ALTER COLUMN status TYPE export_status_with_alignment USING status::text::export_status_with_alignment;
DROP TYPE export_status;
ALTER TYPE export_status_with_alignment RENAME TO export_status;
ALTER TABLE clip_exports ALTER COLUMN status SET DEFAULT 'processing';
ALTER TABLE stitch_jobs ALTER COLUMN status SET DEFAULT 'queued';
ALTER TABLE compose_jobs ALTER COLUMN status SET DEFAULT 'queued';
CREATE INDEX idx_clip_exports_queue ON clip_exports(status, created_at)
    WHERE status IN ('queued', 'processing');
CREATE INDEX idx_stitch_jobs_queue ON stitch_jobs(status, created_at)
    WHERE status IN ('queued', 'processing');
CREATE INDEX idx_stitch_jobs_queue_priority ON stitch_jobs(priority, created_at)
    WHERE status = 'queued';
CREATE INDEX idx_stitch_jobs_queue_position ON stitch_jobs(priority, queue_pos, created_at)
    WHERE status = 'queued';
CREATE INDEX idx_compose_jobs_status ON compose_jobs(status);
CREATE TRIGGER stitch_jobs_queue_notify AFTER UPDATE OF status, priority, queue_pos, progress_pct, stage, progress_out_us, progress_speed, last_progress_at, poster_path, log_tail ON stitch_jobs FOR EACH ROW EXECUTE FUNCTION notify_stitch_queue_change();

ALTER TABLE ml_jobs DROP CONSTRAINT IF EXISTS ml_jobs_kind_check;
ALTER TABLE ml_jobs ADD CONSTRAINT ml_jobs_kind_check CHECK (
    kind IN ('transcribe','refine_boundaries','context_windows','visual_index','face_index',
             'comment_classify','speech_tone','diarize','audio_events','clip_judgment','voice_match','censor_align')
);
CREATE TABLE IF NOT EXISTS censor_align_cues (
    job_id uuid NOT NULL REFERENCES ml_jobs(id) ON DELETE CASCADE,
    ordinal integer NOT NULL,
    cue_start double precision NOT NULL,
    cue_end double precision NOT NULL,
    text text NOT NULL DEFAULT '',
    PRIMARY KEY (job_id, ordinal)
);
