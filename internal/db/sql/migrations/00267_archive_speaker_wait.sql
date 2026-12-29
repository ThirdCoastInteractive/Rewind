-- +goose Up
-- While a DVR is being replaced its provisional speaker_turns can satisfy
-- the generic dependency check. Do not repeatedly lease the archive job
-- and spend its attempt budget while the real speaker pass is running.
-- +goose StatementBegin
CREATE FUNCTION rewind_waits_for_archive_speakers(p_video uuid)
RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT EXISTS (
        SELECT 1 FROM live_speaker_state s
        WHERE s.video_id=p_video AND COALESCE(s.state->>'archive','')<>''
    ) AND EXISTS (
        SELECT 1 FROM ml_jobs j
        WHERE j.video_id=p_video AND j.kind='diarize'
          AND j.status IN ('queued','processing','waiting_assets','waiting_model','retry_wait')
    ) AND COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='diarize.model'),'off')<>'off';
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION rewind_ml_dependencies_ready(p_video uuid, p_kind text, p_input text)
RETURNS boolean LANGUAGE sql STABLE COST 1000 AS $$
    SELECT CASE WHEN p_kind = 'context_windows' AND p_input LIKE 'live-context:%' THEN true
                WHEN p_kind IN ('context_windows','refine_boundaries','clip_judgment','voice_match')
                  AND rewind_waits_for_archive_speakers(p_video) THEN false
                ELSE rewind_ml_blocking_kind(p_video, p_kind) IS NULL END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION rewind_ml_dependency_reason(p_video uuid,p_kind text,p_input text)
RETURNS text LANGUAGE sql STABLE COST 1000 AS $$
    SELECT CASE WHEN p_kind = 'context_windows' AND p_input LIKE 'live-context:%' THEN ''
                WHEN p_kind IN ('context_windows','refine_boundaries','clip_judgment','voice_match')
                  AND rewind_waits_for_archive_speakers(p_video) THEN 'Waiting for archive speaker analysis'
                ELSE COALESCE((SELECT rewind_ml_dependency_detail(p_video, blocker)
                     FROM rewind_ml_blocking_kind(p_video, p_kind) blocker
                     WHERE blocker IS NOT NULL), '') END;
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION rewind_ml_dependencies_ready(p_video uuid, p_kind text, p_input text)
RETURNS boolean LANGUAGE sql STABLE COST 1000 AS $$
    SELECT CASE WHEN p_kind = 'context_windows' AND p_input LIKE 'live-context:%' THEN true
                ELSE rewind_ml_blocking_kind(p_video, p_kind) IS NULL END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION rewind_ml_dependency_reason(p_video uuid,p_kind text,p_input text)
RETURNS text LANGUAGE sql STABLE COST 1000 AS $$
    SELECT CASE WHEN p_kind = 'context_windows' AND p_input LIKE 'live-context:%' THEN ''
                ELSE COALESCE((SELECT rewind_ml_dependency_detail(p_video, blocker)
                     FROM rewind_ml_blocking_kind(p_video, p_kind) blocker
                     WHERE blocker IS NOT NULL), '') END;
$$;
-- +goose StatementEnd

DROP FUNCTION rewind_waits_for_archive_speakers(uuid);
