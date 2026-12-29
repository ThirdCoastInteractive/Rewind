-- +goose Up
-- Both branches shipped version 209. A database that ran the ML version
-- skipped the thumbnail schema. Restore that schema before installing the
-- merged ML functions. Downgrading to 247 must retain the thumbnail data.
-- +goose StatementBegin
DO $$
BEGIN
    IF to_regclass('thumbnail_templates') IS NULL THEN
        CREATE TABLE thumbnail_templates (
            id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
            key text NOT NULL UNIQUE,
            name text NOT NULL,
            description text NOT NULL DEFAULT '',
            tags text[] NOT NULL DEFAULT '{}',
            spec jsonb NOT NULL,
            preview_path text NOT NULL DEFAULT '',
            version integer NOT NULL DEFAULT 1,
            created_at timestamptz NOT NULL DEFAULT now(),
            updated_at timestamptz NOT NULL DEFAULT now(),
            CONSTRAINT thumbnail_templates_key_check CHECK (key ~ '^[a-z0-9][a-z0-9_-]{0,63}$')
        );

        CREATE TABLE show_themes (
            id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
            key text NOT NULL UNIQUE,
            name text NOT NULL,
            show_creator_id uuid REFERENCES creators(id) ON DELETE SET NULL,
            channel_id uuid REFERENCES channels(id) ON DELETE SET NULL,
            body jsonb NOT NULL,
            created_at timestamptz NOT NULL DEFAULT now(),
            updated_at timestamptz NOT NULL DEFAULT now(),
            CONSTRAINT show_themes_key_check CHECK (key ~ '^[a-z0-9][a-z0-9._-]{0,63}$')
        );
        CREATE INDEX show_themes_creator_idx ON show_themes (show_creator_id) WHERE show_creator_id IS NOT NULL;
        CREATE INDEX show_themes_channel_idx ON show_themes (channel_id) WHERE channel_id IS NOT NULL;

        CREATE TABLE thumbnail_template_usage (
            id bigserial PRIMARY KEY,
            channel_id uuid REFERENCES channels(id) ON DELETE CASCADE,
            template_key text NOT NULL,
            project_id uuid REFERENCES stitch_projects(id) ON DELETE SET NULL,
            video_id uuid REFERENCES videos(id) ON DELETE SET NULL,
            aspect text NOT NULL,
            created_at timestamptz NOT NULL DEFAULT now()
        );
        CREATE INDEX thumbnail_template_usage_channel_recent_idx
            ON thumbnail_template_usage (channel_id, created_at DESC, id DESC);

        CREATE TABLE thumbnail_assets (
            id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
            kind text NOT NULL CHECK (kind IN ('sticker', 'arrow', 'burst', 'texture', 'logo')),
            pack text NOT NULL DEFAULT '',
            key text NOT NULL,
            path text NOT NULL,
            mime text NOT NULL DEFAULT '',
            owner_id uuid,
            created_at timestamptz NOT NULL DEFAULT now(),
            UNIQUE (kind, pack, key)
        );
    END IF;
END;
$$;
-- +goose StatementEnd

-- Keep diarize.model checks consistent across dependency branches and avoid
-- blocking refine_boundaries/clip_judgment on an absent or cancelled voice_match.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION rewind_ml_dependencies_ready(p_video uuid, p_kind text, p_input text)
RETURNS boolean LANGUAGE plpgsql STABLE COST 1000 AS $$
DECLARE required text[];
BEGIN
    required := CASE p_kind
      WHEN 'diarize' THEN ARRAY[]::text[]
      WHEN 'voice_match' THEN ARRAY['diarize']
      WHEN 'context_windows' THEN ARRAY['transcribe','audio_events','diarize']
      WHEN 'refine_boundaries' THEN ARRAY['transcribe','diarize','context_windows']
      WHEN 'clip_judgment' THEN ARRAY['transcribe','diarize','context_windows','refine_boundaries']
      ELSE ARRAY[]::text[] END;
    IF EXISTS (SELECT 1 FROM ml_jobs upstream WHERE upstream.video_id=p_video
        AND upstream.kind=ANY(required)
        AND (upstream.kind<>'audio_events' OR COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='audio_events.model'),'yamnet')<>'off')
        AND (upstream.kind NOT IN ('diarize','voice_match') OR COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='diarize.model'),'off')<>'off')
        AND NOT (
          (upstream.kind='transcribe' AND COALESCE((SELECT analysis_ready FROM video_transcripts WHERE video_id=p_video
            ORDER BY CASE WHEN lang::text='en' THEN 0 ELSE 1 END, lang LIMIT 1),false))
          OR (upstream.kind='audio_events' AND EXISTS (SELECT 1 FROM audio_event_sets WHERE video_id=p_video AND status='succeeded'))
          OR (upstream.kind='diarize' AND EXISTS (SELECT 1 FROM speaker_turns WHERE video_id=p_video AND source_fingerprint<>''))
        )
        AND (
          (upstream.status IN ('queued','processing','waiting_assets','waiting_model','retry_wait','paused')
            AND NOT EXISTS (SELECT 1 FROM ml_jobs prior WHERE prior.video_id=p_video AND prior.kind=upstream.kind AND prior.status='succeeded'))
          OR (upstream.status IN ('failed','cancelled') AND NOT EXISTS (
            SELECT 1 FROM ml_jobs replacement WHERE replacement.video_id=p_video AND replacement.kind=upstream.kind
              AND replacement.status='succeeded' AND replacement.updated_at>=upstream.updated_at)))) THEN
        RETURN false;
    END IF;
    IF p_kind='voice_match' THEN
        RETURN EXISTS (SELECT 1 FROM speaker_turns WHERE video_id=p_video AND source_fingerprint<>'');
    END IF;
    IF p_kind IN ('context_windows','refine_boundaries','clip_judgment') THEN
        IF COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='diarize.model'),'off')<>'off'
            AND NOT EXISTS (SELECT 1 FROM speaker_turns WHERE video_id=p_video AND source_fingerprint<>'') THEN RETURN false; END IF;
        IF p_kind='context_windows'
            AND COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='audio_events.model'),'yamnet')<>'off'
            AND NOT EXISTS (SELECT 1 FROM audio_event_sets WHERE video_id=p_video AND status='succeeded') THEN RETURN false; END IF;
        IF NOT COALESCE((SELECT analysis_ready FROM video_transcripts WHERE video_id=p_video
          ORDER BY CASE WHEN lang::text='en' THEN 0 ELSE 1 END,lang LIMIT 1),false) THEN RETURN false; END IF;
    END IF;
    RETURN true;
EXCEPTION WHEN invalid_text_representation OR numeric_value_out_of_range OR invalid_parameter_value THEN
    RETURN false;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION rewind_ml_dependency_reason(p_video uuid,p_kind text,p_input text)
RETURNS text LANGUAGE plpgsql STABLE COST 1000 AS $$
DECLARE required text[]; upstream_kind text;
BEGIN
    IF rewind_ml_dependencies_ready(p_video,p_kind,p_input) THEN RETURN ''; END IF;
    required := CASE p_kind
      WHEN 'diarize' THEN ARRAY[]::text[]
      WHEN 'voice_match' THEN ARRAY['diarize']
      WHEN 'context_windows' THEN ARRAY['transcribe','audio_events','diarize']
      WHEN 'refine_boundaries' THEN ARRAY['transcribe','diarize','context_windows']
      WHEN 'clip_judgment' THEN ARRAY['transcribe','diarize','context_windows','refine_boundaries']
      ELSE ARRAY[]::text[] END;
    SELECT upstream.kind INTO upstream_kind FROM ml_jobs upstream WHERE upstream.video_id=p_video AND upstream.kind=ANY(required)
      AND (upstream.kind<>'audio_events' OR COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='audio_events.model'),'yamnet')<>'off')
      AND (upstream.kind NOT IN ('diarize','voice_match') OR COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='diarize.model'),'off')<>'off')
      AND NOT (
        (upstream.kind='transcribe' AND COALESCE((SELECT analysis_ready FROM video_transcripts WHERE video_id=p_video
          ORDER BY CASE WHEN lang::text='en' THEN 0 ELSE 1 END, lang LIMIT 1),false))
        OR (upstream.kind='audio_events' AND EXISTS (SELECT 1 FROM audio_event_sets WHERE video_id=p_video AND status='succeeded'))
        OR (upstream.kind='diarize' AND EXISTS (SELECT 1 FROM speaker_turns WHERE video_id=p_video AND source_fingerprint<>''))
      )
      AND ((upstream.status IN ('queued','processing','waiting_assets','waiting_model','retry_wait','paused')
          AND NOT EXISTS (SELECT 1 FROM ml_jobs prior WHERE prior.video_id=p_video AND prior.kind=upstream.kind AND prior.status='succeeded'))
        OR (upstream.status IN ('failed','cancelled') AND NOT EXISTS (
          SELECT 1 FROM ml_jobs replacement WHERE replacement.video_id=p_video AND replacement.kind=upstream.kind
            AND replacement.status='succeeded' AND replacement.updated_at>=upstream.updated_at)))
      ORDER BY array_position(required,upstream.kind),upstream.created_at LIMIT 1;
    IF upstream_kind IS NOT NULL THEN RETURN rewind_ml_dependency_detail(p_video, upstream_kind); END IF;
    IF p_kind='voice_match' THEN RETURN 'dependency:diarize'; END IF;
    IF COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='diarize.model'),'off')<>'off'
      AND NOT EXISTS (SELECT 1 FROM speaker_turns WHERE video_id=p_video AND source_fingerprint<>'') THEN RETURN rewind_ml_dependency_detail(p_video, 'diarize'); END IF;
    IF p_kind='context_windows'
      AND COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='audio_events.model'),'yamnet')<>'off'
      AND NOT EXISTS (SELECT 1 FROM audio_event_sets WHERE video_id=p_video AND status='succeeded') THEN RETURN rewind_ml_dependency_detail(p_video, 'audio_events'); END IF;
    IF p_kind IN ('context_windows','refine_boundaries','clip_judgment')
      AND NOT COALESCE((SELECT analysis_ready FROM video_transcripts WHERE video_id=p_video
        ORDER BY CASE WHEN lang::text='en' THEN 0 ELSE 1 END,lang LIMIT 1),false) THEN RETURN rewind_ml_dependency_detail(p_video, 'transcribe'); END IF;
    RETURN '';
END;
$$;
-- +goose StatementEnd

-- Reset attempt cap, transport failures, wait state, and parked priority on
-- explicit operator retry/requeue so retrying an attempt-capped or parked job
-- actually claims and runs instead of failing immediately in ClaimMLJob.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION rewind_requeue_ml_job_if_available(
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

-- +goose Down
-- Restore migration 00200 and 00140 functions.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION rewind_requeue_ml_job_if_available(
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
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION rewind_ml_dependencies_ready(p_video uuid, p_kind text, p_input text)
RETURNS boolean LANGUAGE plpgsql STABLE COST 1000 AS $$
DECLARE required text[];
BEGIN
    required := CASE p_kind
      WHEN 'diarize' THEN ARRAY[]::text[]
      WHEN 'voice_match' THEN ARRAY['diarize']
      WHEN 'context_windows' THEN ARRAY['transcribe','audio_events','diarize']
      WHEN 'refine_boundaries' THEN ARRAY['transcribe','diarize','voice_match','context_windows']
      WHEN 'clip_judgment' THEN ARRAY['transcribe','diarize','voice_match','context_windows','refine_boundaries']
      ELSE ARRAY[]::text[] END;
    IF EXISTS (SELECT 1 FROM ml_jobs upstream WHERE upstream.video_id=p_video
        AND upstream.kind=ANY(required)
        AND (upstream.kind<>'audio_events' OR COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='audio_events.model'),'yamnet')<>'off')
        AND (upstream.kind NOT IN ('diarize','voice_match') OR COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='diarize.model'),'off')<>'off')
        AND (upstream.kind<>'voice_match' OR NOT EXISTS (SELECT 1 FROM speaker_turns WHERE video_id=p_video)
          OR upstream.input_hash=(SELECT source_fingerprint || ':' || turn_hash FROM speaker_turns WHERE video_id=p_video))
        AND NOT (
          (upstream.kind='transcribe' AND COALESCE((SELECT analysis_ready FROM video_transcripts WHERE video_id=p_video
            ORDER BY CASE WHEN lang::text='en' THEN 0 ELSE 1 END, lang LIMIT 1),false))
          OR (upstream.kind='audio_events' AND EXISTS (SELECT 1 FROM audio_event_sets WHERE video_id=p_video AND status='succeeded'))
          OR (upstream.kind='diarize' AND EXISTS (SELECT 1 FROM speaker_turns WHERE video_id=p_video AND source_fingerprint<>''))
        )
        AND (
          (upstream.status IN ('queued','processing','waiting_assets','waiting_model','retry_wait','paused')
            AND NOT EXISTS (SELECT 1 FROM ml_jobs prior WHERE prior.video_id=p_video AND prior.kind=upstream.kind AND prior.status='succeeded'))
          OR (upstream.status IN ('failed','cancelled') AND NOT EXISTS (
            SELECT 1 FROM ml_jobs replacement WHERE replacement.video_id=p_video AND replacement.kind=upstream.kind
              AND replacement.status='succeeded' AND replacement.updated_at>=upstream.updated_at)))) THEN
        RETURN false;
    END IF;
    IF p_kind='voice_match' THEN
        RETURN EXISTS (SELECT 1 FROM speaker_turns WHERE video_id=p_video AND source_fingerprint<>'');
    END IF;
    IF p_kind IN ('context_windows','refine_boundaries','clip_judgment') THEN
        IF COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='diarize.model'),'off')='nemotron-3'
            AND NOT EXISTS (SELECT 1 FROM speaker_turns WHERE video_id=p_video AND source_fingerprint<>'') THEN RETURN false; END IF;
        IF p_kind='context_windows'
            AND COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='audio_events.model'),'yamnet')<>'off'
            AND NOT EXISTS (SELECT 1 FROM audio_event_sets WHERE video_id=p_video AND status='succeeded') THEN RETURN false; END IF;
        IF NOT COALESCE((SELECT analysis_ready FROM video_transcripts WHERE video_id=p_video
          ORDER BY CASE WHEN lang::text='en' THEN 0 ELSE 1 END,lang LIMIT 1),false) THEN RETURN false; END IF;
    END IF;
    RETURN true;
EXCEPTION WHEN invalid_text_representation OR numeric_value_out_of_range OR invalid_parameter_value THEN
    RETURN false;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION rewind_ml_dependency_reason(p_video uuid,p_kind text,p_input text)
RETURNS text LANGUAGE plpgsql STABLE COST 1000 AS $$
DECLARE required text[]; upstream_kind text;
BEGIN
    IF rewind_ml_dependencies_ready(p_video,p_kind,p_input) THEN RETURN ''; END IF;
    required := CASE p_kind
      WHEN 'diarize' THEN ARRAY[]::text[]
      WHEN 'voice_match' THEN ARRAY['diarize']
      WHEN 'context_windows' THEN ARRAY['transcribe','audio_events','diarize']
      WHEN 'refine_boundaries' THEN ARRAY['transcribe','diarize','voice_match','context_windows']
      WHEN 'clip_judgment' THEN ARRAY['transcribe','diarize','voice_match','context_windows','refine_boundaries']
      ELSE ARRAY[]::text[] END;
    SELECT upstream.kind INTO upstream_kind FROM ml_jobs upstream WHERE upstream.video_id=p_video AND upstream.kind=ANY(required)
      AND (upstream.kind<>'audio_events' OR COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='audio_events.model'),'yamnet')<>'off')
      AND (upstream.kind NOT IN ('diarize','voice_match') OR COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='diarize.model'),'off')<>'off')
      AND (upstream.kind<>'voice_match' OR NOT EXISTS (SELECT 1 FROM speaker_turns WHERE video_id=p_video)
        OR upstream.input_hash=(SELECT source_fingerprint || ':' || turn_hash FROM speaker_turns WHERE video_id=p_video))
      AND NOT (
        (upstream.kind='transcribe' AND COALESCE((SELECT analysis_ready FROM video_transcripts WHERE video_id=p_video
          ORDER BY CASE WHEN lang::text='en' THEN 0 ELSE 1 END, lang LIMIT 1),false))
        OR (upstream.kind='audio_events' AND EXISTS (SELECT 1 FROM audio_event_sets WHERE video_id=p_video AND status='succeeded'))
        OR (upstream.kind='diarize' AND EXISTS (SELECT 1 FROM speaker_turns WHERE video_id=p_video AND source_fingerprint<>''))
      )
      AND ((upstream.status IN ('queued','processing','waiting_assets','waiting_model','retry_wait','paused')
          AND NOT EXISTS (SELECT 1 FROM ml_jobs prior WHERE prior.video_id=p_video AND prior.kind=upstream.kind AND prior.status='succeeded'))
        OR (upstream.status IN ('failed','cancelled') AND NOT EXISTS (
          SELECT 1 FROM ml_jobs replacement WHERE replacement.video_id=p_video AND replacement.kind=upstream.kind
            AND replacement.status='succeeded' AND replacement.updated_at>=upstream.updated_at)))
      ORDER BY array_position(required,upstream.kind),upstream.created_at LIMIT 1;
    IF upstream_kind IS NOT NULL THEN RETURN rewind_ml_dependency_detail(p_video, upstream_kind); END IF;
    IF p_kind='voice_match' THEN RETURN 'dependency:diarize'; END IF;
    IF COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='diarize.model'),'off')='nemotron-3'
      AND NOT EXISTS (SELECT 1 FROM speaker_turns WHERE video_id=p_video AND source_fingerprint<>'') THEN RETURN rewind_ml_dependency_detail(p_video, 'diarize'); END IF;
    IF p_kind='context_windows'
      AND COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='audio_events.model'),'yamnet')<>'off'
      AND NOT EXISTS (SELECT 1 FROM audio_event_sets WHERE video_id=p_video AND status='succeeded') THEN RETURN rewind_ml_dependency_detail(p_video, 'audio_events'); END IF;
    IF p_kind IN ('context_windows','refine_boundaries','clip_judgment')
      AND NOT COALESCE((SELECT analysis_ready FROM video_transcripts WHERE video_id=p_video
        ORDER BY CASE WHEN lang::text='en' THEN 0 ELSE 1 END,lang LIMIT 1),false) THEN RETURN rewind_ml_dependency_detail(p_video, 'transcribe'); END IF;
    RETURN '';
END;
$$;
-- +goose StatementEnd
