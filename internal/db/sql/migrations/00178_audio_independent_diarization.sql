-- +goose Up
-- Sound events remain available as optional context evidence, but diarization
-- and speaker-dependent jobs never wait on that optional runtime or artifact.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION rewind_ml_dependencies_ready(p_video uuid, p_kind text, p_input text)
RETURNS boolean LANGUAGE plpgsql STABLE COST 1000 AS $$
DECLARE required text[];
BEGIN
    required := CASE p_kind
      WHEN 'diarize' THEN ARRAY[]::text[]
      WHEN 'voice_match' THEN ARRAY['diarize']
      WHEN 'context_windows' THEN ARRAY['transcribe','diarize','voice_match']
      WHEN 'refine_boundaries' THEN ARRAY['transcribe','diarize','voice_match','context_windows']
      WHEN 'clip_judgment' THEN ARRAY['transcribe','diarize','voice_match','context_windows','refine_boundaries']
      ELSE ARRAY[]::text[] END;
    IF EXISTS (SELECT 1 FROM ml_jobs upstream WHERE upstream.video_id=p_video
        AND upstream.kind=ANY(required)
        AND (upstream.kind NOT IN ('diarize','voice_match') OR COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='diarize.model'),'off')<>'off')
        AND (upstream.kind<>'voice_match' OR NOT EXISTS (SELECT 1 FROM speaker_turns WHERE video_id=p_video)
          OR upstream.input_hash=(SELECT source_fingerprint || ':' || turn_hash FROM speaker_turns WHERE video_id=p_video))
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
      WHEN 'context_windows' THEN ARRAY['transcribe','diarize','voice_match']
      WHEN 'refine_boundaries' THEN ARRAY['transcribe','diarize','voice_match','context_windows']
      WHEN 'clip_judgment' THEN ARRAY['transcribe','diarize','voice_match','context_windows','refine_boundaries']
      ELSE ARRAY[]::text[] END;
    SELECT upstream.kind INTO upstream_kind FROM ml_jobs upstream WHERE upstream.video_id=p_video AND upstream.kind=ANY(required)
      AND (upstream.kind NOT IN ('diarize','voice_match') OR COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='diarize.model'),'off')<>'off')
      AND (upstream.kind<>'voice_match' OR NOT EXISTS (SELECT 1 FROM speaker_turns WHERE video_id=p_video)
        OR upstream.input_hash=(SELECT source_fingerprint || ':' || turn_hash FROM speaker_turns WHERE video_id=p_video))
      AND ((upstream.status IN ('queued','processing','waiting_assets','waiting_model','retry_wait','paused')
          AND NOT EXISTS (SELECT 1 FROM ml_jobs prior WHERE prior.video_id=p_video AND prior.kind=upstream.kind AND prior.status='succeeded'))
        OR (upstream.status IN ('failed','cancelled') AND NOT EXISTS (
          SELECT 1 FROM ml_jobs replacement WHERE replacement.video_id=p_video AND replacement.kind=upstream.kind
            AND replacement.status='succeeded' AND replacement.updated_at>=upstream.updated_at)))
      ORDER BY array_position(required,upstream.kind),upstream.created_at LIMIT 1;
    IF upstream_kind IS NOT NULL THEN RETURN 'dependency:' || upstream_kind; END IF;
    IF p_kind='voice_match' THEN RETURN 'dependency:diarize'; END IF;
    IF COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='diarize.model'),'off')='nemotron-3'
      AND NOT EXISTS (SELECT 1 FROM speaker_turns WHERE video_id=p_video AND source_fingerprint<>'') THEN RETURN 'dependency:diarize'; END IF;
    IF p_kind IN ('context_windows','refine_boundaries','clip_judgment')
      AND NOT COALESCE((SELECT analysis_ready FROM video_transcripts WHERE video_id=p_video
        ORDER BY CASE WHEN lang::text='en' THEN 0 ELSE 1 END,lang LIMIT 1),false) THEN RETURN 'dependency:transcribe'; END IF;
    RETURN '';
END;
$$;
-- +goose StatementEnd

-- Default creator policies no longer auto-queue optional sound events.
ALTER TABLE creators ALTER COLUMN analyses SET DEFAULT '{transcribe,diarize}';

-- +goose Down
-- Restore the dependency behavior installed by migration 00156.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION rewind_ml_dependencies_ready(p_video uuid, p_kind text, p_input text)
RETURNS boolean LANGUAGE plpgsql STABLE COST 1000 AS $$
DECLARE required text[];
BEGIN
    required := CASE p_kind
      WHEN 'diarize' THEN ARRAY['audio_events']
      WHEN 'voice_match' THEN ARRAY['audio_events','diarize']
      WHEN 'context_windows' THEN ARRAY['transcribe','audio_events','diarize','voice_match']
      WHEN 'refine_boundaries' THEN ARRAY['transcribe','audio_events','diarize','voice_match','context_windows']
      WHEN 'clip_judgment' THEN ARRAY['transcribe','audio_events','diarize','voice_match','context_windows','refine_boundaries']
      ELSE ARRAY[]::text[] END;
    IF EXISTS (SELECT 1 FROM ml_jobs upstream WHERE upstream.video_id=p_video AND upstream.kind=ANY(required)
        AND (upstream.kind<>'audio_events' OR COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='audio_events.model'),'yamnet')<>'off')
        AND (upstream.kind NOT IN ('diarize','voice_match') OR COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='diarize.model'),'off')<>'off')
        AND (upstream.kind<>'voice_match' OR NOT EXISTS (SELECT 1 FROM speaker_turns WHERE video_id=p_video)
          OR upstream.input_hash=(SELECT source_fingerprint || ':' || turn_hash FROM speaker_turns WHERE video_id=p_video))
        AND ((upstream.status IN ('queued','processing','waiting_assets','waiting_model','retry_wait','paused')
            AND NOT EXISTS (SELECT 1 FROM ml_jobs prior WHERE prior.video_id=p_video AND prior.kind=upstream.kind AND prior.status='succeeded'))
          OR (upstream.status IN ('failed','cancelled') AND NOT EXISTS (
            SELECT 1 FROM ml_jobs replacement WHERE replacement.video_id=p_video AND replacement.kind=upstream.kind
              AND replacement.status='succeeded' AND replacement.updated_at>=upstream.updated_at)))) THEN RETURN false; END IF;
    IF p_kind='diarize' AND COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='audio_events.model'),'yamnet')='yamnet' THEN
        RETURN EXISTS (SELECT 1 FROM audio_event_sets WHERE video_id=p_video AND status='succeeded'
            AND (source_fingerprint=split_part(p_input,':',1) OR updated_at>COALESCE((SELECT min(created_at) FROM ml_jobs
              WHERE video_id=p_video AND kind=p_kind AND input_hash=p_input),'infinity'::timestamptz)));
    END IF;
    IF p_kind='voice_match' THEN RETURN EXISTS (SELECT 1 FROM speaker_turns WHERE video_id=p_video AND source_fingerprint<>''); END IF;
    IF p_kind IN ('context_windows','refine_boundaries','clip_judgment') THEN
        IF COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='audio_events.model'),'yamnet')='yamnet'
            AND NOT EXISTS (SELECT 1 FROM audio_event_sets WHERE video_id=p_video AND status='succeeded') THEN RETURN false; END IF;
        IF COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='diarize.model'),'off')='nemotron-3'
            AND NOT EXISTS (SELECT 1 FROM speaker_turns WHERE video_id=p_video AND source_fingerprint<>'') THEN RETURN false; END IF;
        IF NOT COALESCE((SELECT analysis_ready FROM video_transcripts WHERE video_id=p_video
          ORDER BY CASE WHEN lang::text='en' THEN 0 ELSE 1 END,lang LIMIT 1),false) THEN RETURN false; END IF;
    END IF;
    RETURN true;
EXCEPTION WHEN invalid_text_representation OR numeric_value_out_of_range OR invalid_parameter_value THEN RETURN false;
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
      WHEN 'diarize' THEN ARRAY['audio_events']
      WHEN 'voice_match' THEN ARRAY['audio_events','diarize']
      WHEN 'context_windows' THEN ARRAY['transcribe','audio_events','diarize','voice_match']
      WHEN 'refine_boundaries' THEN ARRAY['transcribe','audio_events','diarize','voice_match','context_windows']
      WHEN 'clip_judgment' THEN ARRAY['transcribe','audio_events','diarize','voice_match','context_windows','refine_boundaries']
      ELSE ARRAY[]::text[] END;
    SELECT upstream.kind INTO upstream_kind FROM ml_jobs upstream WHERE upstream.video_id=p_video AND upstream.kind=ANY(required)
        AND (upstream.kind<>'audio_events' OR COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='audio_events.model'),'yamnet')<>'off')
        AND (upstream.kind NOT IN ('diarize','voice_match') OR COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='diarize.model'),'off')<>'off')
      AND (upstream.kind<>'voice_match' OR NOT EXISTS (SELECT 1 FROM speaker_turns WHERE video_id=p_video)
        OR upstream.input_hash=(SELECT source_fingerprint || ':' || turn_hash FROM speaker_turns WHERE video_id=p_video))
      AND ((upstream.status IN ('queued','processing','waiting_assets','waiting_model','retry_wait','paused')
          AND NOT EXISTS (SELECT 1 FROM ml_jobs prior WHERE prior.video_id=p_video AND prior.kind=upstream.kind AND prior.status='succeeded'))
        OR (upstream.status IN ('failed','cancelled') AND NOT EXISTS (SELECT 1 FROM ml_jobs replacement
          WHERE replacement.video_id=p_video AND replacement.kind=upstream.kind AND replacement.status='succeeded' AND replacement.updated_at>=upstream.updated_at)))
      ORDER BY array_position(required,upstream.kind),upstream.created_at LIMIT 1;
    IF upstream_kind IS NOT NULL THEN RETURN 'dependency:' || upstream_kind; END IF;
    IF p_kind='diarize' OR p_kind='voice_match' THEN RETURN 'dependency:audio_events'; END IF;
    IF COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='audio_events.model'),'yamnet')='yamnet'
      AND NOT EXISTS (SELECT 1 FROM audio_event_sets WHERE video_id=p_video AND status='succeeded') THEN RETURN 'dependency:audio_events'; END IF;
    IF COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='diarize.model'),'off')='nemotron-3'
      AND NOT EXISTS (SELECT 1 FROM speaker_turns WHERE video_id=p_video AND source_fingerprint<>'') THEN RETURN 'dependency:diarize'; END IF;
    RETURN 'dependency:transcribe';
END;
$$;
-- +goose StatementEnd
ALTER TABLE creators ALTER COLUMN analyses SET DEFAULT '{transcribe,audio_events,diarize}';
