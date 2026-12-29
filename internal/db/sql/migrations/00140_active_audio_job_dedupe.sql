-- +goose Up
-- Keep one active follow-on job per video and kind before enforcing enqueue dedupe.
-- Refuse to guess if two already-running workers exist for the same job kind.
LOCK TABLE ml_jobs IN SHARE ROW EXCLUSIVE MODE;
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (
        SELECT 1
        FROM ml_jobs
        WHERE kind IN ('diarize', 'audio_events')
          AND status = 'processing'
        GROUP BY video_id, kind
        HAVING count(*) > 1
    ) THEN
        RAISE EXCEPTION 'multiple processing diarize/audio_events jobs exist for one video; reconcile before applying active job dedupe';
    END IF;
END $$;
-- +goose StatementEnd

-- Keep the sole processing row when present; otherwise keep the oldest row.
-- Duplicate queue rows are superseded without changing video or media records.
WITH ranked AS (
    SELECT id,
           row_number() OVER (
               PARTITION BY video_id, kind
               ORDER BY CASE WHEN status = 'processing' THEN 0 ELSE 1 END,
                        created_at,
                        id
           ) AS position
    FROM ml_jobs
    WHERE kind IN ('diarize', 'audio_events')
      AND status IN ('queued', 'processing', 'retry_wait', 'waiting_model', 'waiting_assets')
)
UPDATE ml_jobs j
SET status = 'superseded',
    last_error = 'duplicate active follow-on job superseded during deduplication',
    locked_at = NULL,
    locked_by = '',
    lease_token = NULL,
    updated_at = now()
FROM ranked r
WHERE j.id = r.id
  AND r.position > 1;

CREATE UNIQUE INDEX ml_jobs_one_active_audio_followon_per_video
    ON ml_jobs (video_id, kind)
    WHERE kind IN ('diarize', 'audio_events')
      AND status IN ('queued', 'processing', 'retry_wait', 'waiting_model', 'waiting_assets');

-- Catch only this partial-index conflict. Other unique violations remain errors.
-- +goose StatementBegin
CREATE FUNCTION rewind_requeue_ml_job_if_available(
    p_video_id uuid, p_kind text, p_transcript_hash text, p_model_digest text,
    p_prompt_version text, p_input_hash text
) RETURNS void LANGUAGE plpgsql AS $$
DECLARE
    violated_constraint text;
BEGIN
    PERFORM pg_advisory_xact_lock(hashtextextended(p_video_id::text || ':' || p_kind, 0));
    UPDATE ml_jobs
    SET status = 'queued',
        failure_count = 0,
        retry_at = now(),
        last_error = '',
        locked_at = NULL,
        locked_by = '',
        lease_token = NULL,
        updated_at = now()
    WHERE video_id = p_video_id
      AND kind = p_kind
      AND transcript_hash = p_transcript_hash
      AND model_digest = p_model_digest
      AND prompt_version = p_prompt_version
      AND input_hash = p_input_hash
      AND status IN ('failed', 'succeeded', 'waiting_model', 'waiting_assets', 'retry_wait', 'superseded', 'paused', 'cancelled')
      AND (
        p_kind NOT IN ('diarize', 'audio_events')
        OR NOT EXISTS (
            SELECT 1 FROM ml_jobs active
            WHERE active.video_id = p_video_id
              AND active.kind = p_kind
              AND active.id <> ml_jobs.id
              AND active.status IN ('queued', 'processing', 'retry_wait', 'waiting_model', 'waiting_assets')
        )
      );
EXCEPTION WHEN unique_violation THEN
    GET STACKED DIAGNOSTICS violated_constraint = CONSTRAINT_NAME;
    IF violated_constraint IS DISTINCT FROM 'ml_jobs_one_active_audio_followon_per_video' THEN
        RAISE;
    END IF;
END;
$$;
-- +goose StatementEnd

-- Retry returns zero on the same active-slot conflict, including races after its
-- NOT EXISTS check. Its PL/pgSQL statement gets a fresh READ COMMITTED snapshot
-- after acquiring the per-video/kind advisory lock.
-- +goose StatementBegin
CREATE FUNCTION rewind_retry_ml_job_if_available(p_id uuid) RETURNS bigint
LANGUAGE plpgsql AS $$
DECLARE
    target_video uuid;
    target_kind text;
    changed bigint;
    violated_constraint text;
BEGIN
    SELECT video_id, kind INTO target_video, target_kind FROM ml_jobs WHERE id = p_id;
    IF NOT FOUND THEN
        RETURN 0;
    END IF;
    PERFORM pg_advisory_xact_lock(hashtextextended(target_video::text || ':' || target_kind, 0));
    UPDATE ml_jobs
    SET status = 'queued',
        failure_count = 0,
        retry_at = now(),
        last_error = '',
        locked_at = NULL,
        locked_by = '',
        lease_token = NULL,
        updated_at = now()
    WHERE id = p_id
      AND status IN ('failed', 'retry_wait', 'waiting_model', 'waiting_assets', 'superseded', 'paused', 'cancelled')
      AND (
        target_kind NOT IN ('diarize', 'audio_events')
        OR NOT EXISTS (
            SELECT 1 FROM ml_jobs active
            WHERE active.video_id = target_video
              AND active.kind = target_kind
              AND active.id <> p_id
              AND active.status IN ('queued', 'processing', 'retry_wait', 'waiting_model', 'waiting_assets')
        )
      );
    GET DIAGNOSTICS changed = ROW_COUNT;
    RETURN changed;
EXCEPTION WHEN unique_violation THEN
    GET STACKED DIAGNOSTICS violated_constraint = CONSTRAINT_NAME;
    IF violated_constraint = 'ml_jobs_one_active_audio_followon_per_video' THEN
        RETURN 0;
    END IF;
    RAISE;
END;
$$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION IF EXISTS rewind_retry_ml_job_if_available(uuid);
DROP FUNCTION IF EXISTS rewind_requeue_ml_job_if_available(uuid, text, text, text, text, text);
DROP INDEX IF EXISTS ml_jobs_one_active_audio_followon_per_video;
