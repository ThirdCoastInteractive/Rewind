-- +goose Up

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION rewind_ml_status_actions(p_status text) RETURNS text[]
LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
    SELECT CASE
      WHEN p_status = 'queued' THEN ARRAY['pause','cancel','priority']
      WHEN p_status = 'processing' THEN ARRAY['pause','cancel']
      WHEN p_status IN ('waiting_model','waiting_assets','retry_wait') THEN ARRAY['pause','cancel','priority','retry']
      WHEN p_status = 'paused' THEN ARRAY['resume','cancel','retry']
      WHEN p_status IN ('failed','superseded','cancelled') THEN ARRAY['retry']
      ELSE ARRAY[]::text[]
    END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION rewind_ml_allowed_actions(p_id uuid, p_video uuid, p_kind text, p_status text)
RETURNS text[] LANGUAGE plpgsql STABLE AS $$
DECLARE actions text[] := rewind_ml_status_actions(p_status);
BEGIN
    IF p_kind IN ('diarize', 'audio_events') AND 'retry' = ANY(actions) THEN
        IF EXISTS (SELECT 1 FROM ml_jobs a WHERE a.video_id=p_video AND a.kind=p_kind AND a.id<>p_id
                     AND a.status IN ('queued','processing','retry_wait','waiting_model','waiting_assets')) THEN
            RETURN array_remove(array_remove(actions, 'retry'), 'resume');
        END IF;
    END IF;
    RETURN actions;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION rewind_retry_ml_job_if_available(p_id uuid) RETURNS bigint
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
        priority = CASE WHEN priority >= 200 THEN 100 ELSE priority END,
        failure_count = 0,
        attempt_cap_count = 0,
        transport_failures = 0,
        wait_reason = '',
        parked_by_runtime = '',
        retry_at = now(),
        last_error = '',
        locked_at = NULL,
        locked_by = '',
        lease_token = NULL,
        updated_at = now()
    WHERE id = p_id
      AND 'retry' = ANY(rewind_ml_allowed_actions(id, video_id, kind, status));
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

-- +goose StatementBegin
CREATE FUNCTION rewind_resume_ml_job_if_available(p_id uuid) RETURNS bigint
LANGUAGE plpgsql AS $$
DECLARE changed bigint; violated_constraint text;
BEGIN
    UPDATE ml_jobs SET status='queued', locked_at=NULL, locked_by='', lease_token=NULL, updated_at=now()
    WHERE id=p_id AND 'resume'=ANY(rewind_ml_allowed_actions(id, video_id, kind, status));
    GET DIAGNOSTICS changed = ROW_COUNT;
    RETURN changed;
EXCEPTION WHEN unique_violation THEN
    GET STACKED DIAGNOSTICS violated_constraint = CONSTRAINT_NAME;
    IF violated_constraint IS DISTINCT FROM 'ml_jobs_one_active_audio_followon_per_video' THEN RAISE; END IF;
    RETURN 0;
END;
$$;
-- +goose StatementEnd

-- +goose Down

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION rewind_retry_ml_job_if_available(p_id uuid) RETURNS bigint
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
        priority = CASE WHEN priority >= 200 THEN 100 ELSE priority END,
        failure_count = 0,
        attempt_cap_count = 0,
        transport_failures = 0,
        wait_reason = '',
        parked_by_runtime = '',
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

DROP FUNCTION rewind_resume_ml_job_if_available(uuid);
DROP FUNCTION rewind_ml_allowed_actions(uuid,uuid,text,text);
DROP FUNCTION rewind_ml_status_actions(text);
