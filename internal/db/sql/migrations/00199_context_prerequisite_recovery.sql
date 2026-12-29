-- +goose Up
-- A transcript whose cues span the file is ready for context.
-- Word gaps inside that span are not a missing transcription.
-- An explicit coverage prefix that stops early still waits.
-- A cancelled prerequisite stays cancelled and says so.
-- A missing file or a coverage_low caption failure says so.
-- A failed or in-flight prerequisite still reports dependency:<kind>.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION rewind_transcript_analysis_ready(p_coverage jsonb,p_cues jsonb,p_duration double precision)
RETURNS boolean LANGUAGE plpgsql IMMUTABLE AS $$
DECLARE segment jsonb; covered double precision:=0; total_covered double precision:=0;
 span_start double precision; span_end double precision; has_speech boolean:=false;
 first_start double precision; last_end double precision:=0; max_gap double precision:=0;
BEGIN
 IF COALESCE(p_duration,0)<=0 THEN RETURN false; END IF;
 IF jsonb_typeof(p_coverage)='array' AND jsonb_array_length(p_coverage)>0 THEN
  FOR segment IN SELECT value FROM jsonb_array_elements(p_coverage) ORDER BY (value->>0)::float8 LOOP
   IF jsonb_typeof(segment)<>'array' OR jsonb_array_length(segment)<>2 THEN RETURN false; END IF;
   IF jsonb_typeof(segment->0) IS DISTINCT FROM 'number' OR jsonb_typeof(segment->1) IS DISTINCT FROM 'number' THEN RETURN false; END IF;
   IF (segment->>0)::float8>covered+1 OR (segment->>1)::float8<=(segment->>0)::float8 THEN RETURN false; END IF;
   covered:=greatest(covered,(segment->>1)::float8);
  END LOOP;
  RETURN covered>=p_duration-1;
 END IF;
 IF jsonb_typeof(p_coverage) NOT IN ('array','null') THEN RETURN false; END IF;
 IF jsonb_typeof(p_cues)<>'array' THEN RETURN false; END IF;
 FOR segment IN SELECT value FROM jsonb_array_elements(p_cues) ORDER BY (value->>'start')::float8 LOOP
  IF jsonb_typeof(segment->'start') IS DISTINCT FROM 'number' OR jsonb_typeof(segment->'end') IS DISTINCT FROM 'number' THEN CONTINUE; END IF;
  span_start:=greatest(0,(segment->>'start')::float8); span_end:=least(p_duration,(segment->>'end')::float8);
  IF span_end<=span_start THEN CONTINUE; END IF;
  IF lower(regexp_replace(trim(both '[](){} ' from btrim(COALESCE(segment->>'text',''))),'\s+',' ','g')) NOT IN ('no audio','blank_audio','blank audio','silence') THEN has_speech:=true; END IF;
  IF first_start IS NULL OR span_start<first_start THEN first_start:=span_start; END IF;
  IF covered>0 AND span_start-covered>max_gap THEN max_gap:=span_start-covered; END IF;
  total_covered:=total_covered+greatest(0,span_end-greatest(span_start,covered));
  covered:=greatest(covered,span_end);
  IF span_end>last_end THEN last_end:=span_end; END IF;
 END LOOP;
 IF has_speech AND total_covered/p_duration>=0.95 THEN RETURN true; END IF;
 IF has_speech AND first_start IS NOT NULL AND first_start<=180 AND last_end>=p_duration-60 AND max_gap<=180 THEN RETURN true; END IF;
 RETURN false;
EXCEPTION WHEN invalid_text_representation OR numeric_value_out_of_range OR invalid_parameter_value THEN RETURN false;
END;
$$;
-- +goose StatementEnd

UPDATE video_transcripts t
SET analysis_ready = ready.ok
FROM (
    SELECT t2.id, rewind_transcript_analysis_ready(t2.coverage, t2.cues, COALESCE(v.duration_seconds, 0)) AS ok
    FROM video_transcripts t2
    JOIN videos v ON v.id = t2.video_id
    WHERE NOT t2.analysis_ready
) ready
WHERE t.id = ready.id AND t.analysis_ready IS DISTINCT FROM ready.ok;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION rewind_ml_dependency_detail(p_video uuid, p_kind text)
RETURNS text LANGUAGE plpgsql STABLE AS $$
DECLARE latest_status text; latest_error text;
BEGIN
    IF EXISTS (
        SELECT 1 FROM ml_jobs active
        WHERE active.video_id=p_video AND active.kind=p_kind
          AND active.status IN ('queued','processing','waiting_assets','waiting_model','retry_wait','paused')
    ) THEN
        RETURN 'dependency:' || p_kind;
    END IF;
    SELECT j.status, COALESCE(j.last_error, '') INTO latest_status, latest_error
    FROM ml_jobs j
    WHERE j.video_id=p_video AND j.kind=p_kind AND j.status IN ('failed','cancelled')
    ORDER BY j.updated_at DESC
    LIMIT 1;
    IF latest_status='failed' AND latest_error LIKE 'waiting_assets:%' THEN
        RETURN 'missing_file:' || p_kind;
    END IF;
    IF latest_status='failed' AND btrim(latest_error)='coverage_low' THEN
        RETURN 'coverage_low:' || p_kind;
    END IF;
    IF latest_status='cancelled' AND NOT EXISTS (
        SELECT 1 FROM ml_jobs failed
        WHERE failed.video_id=p_video AND failed.kind=p_kind AND failed.status='failed'
    ) THEN
        RETURN 'cancelled:' || p_kind;
    END IF;
    RETURN 'dependency:' || p_kind;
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
      WHEN 'context_windows' THEN ARRAY['transcribe','audio_events','diarize','voice_match']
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

-- +goose Down
-- Restore cue-union readiness and the migration 00198 reason text.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION rewind_ml_dependency_reason(p_video uuid,p_kind text,p_input text)
RETURNS text LANGUAGE plpgsql STABLE COST 1000 AS $$
DECLARE required text[]; upstream_kind text;
BEGIN
    IF rewind_ml_dependencies_ready(p_video,p_kind,p_input) THEN RETURN ''; END IF;
    required := CASE p_kind
      WHEN 'diarize' THEN ARRAY[]::text[]
      WHEN 'voice_match' THEN ARRAY['diarize']
      WHEN 'context_windows' THEN ARRAY['transcribe','audio_events','diarize','voice_match']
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
    IF upstream_kind IS NOT NULL THEN RETURN 'dependency:' || upstream_kind; END IF;
    IF p_kind='voice_match' THEN RETURN 'dependency:diarize'; END IF;
    IF COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='diarize.model'),'off')='nemotron-3'
      AND NOT EXISTS (SELECT 1 FROM speaker_turns WHERE video_id=p_video AND source_fingerprint<>'') THEN RETURN 'dependency:diarize'; END IF;
    IF p_kind='context_windows'
      AND COALESCE((SELECT value #>> '{}' FROM runtime_settings WHERE key='audio_events.model'),'yamnet')<>'off'
      AND NOT EXISTS (SELECT 1 FROM audio_event_sets WHERE video_id=p_video AND status='succeeded') THEN RETURN 'dependency:audio_events'; END IF;
    IF p_kind IN ('context_windows','refine_boundaries','clip_judgment')
      AND NOT COALESCE((SELECT analysis_ready FROM video_transcripts WHERE video_id=p_video
        ORDER BY CASE WHEN lang::text='en' THEN 0 ELSE 1 END,lang LIMIT 1),false) THEN RETURN 'dependency:transcribe'; END IF;
    RETURN '';
END;
$$;
-- +goose StatementEnd

DROP FUNCTION IF EXISTS rewind_ml_dependency_detail(uuid, text);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION rewind_transcript_analysis_ready(p_coverage jsonb,p_cues jsonb,p_duration double precision)
RETURNS boolean LANGUAGE plpgsql IMMUTABLE AS $$
DECLARE segment jsonb; covered double precision:=0; total_covered double precision:=0;
 span_start double precision; span_end double precision; has_speech boolean:=false;
BEGIN
 IF COALESCE(p_duration,0)<=0 THEN RETURN false; END IF;
 IF jsonb_typeof(p_coverage)='array' AND jsonb_array_length(p_coverage)>0 THEN
  FOR segment IN SELECT value FROM jsonb_array_elements(p_coverage) ORDER BY (value->>0)::float8 LOOP
   IF jsonb_typeof(segment)<>'array' OR jsonb_array_length(segment)<>2 THEN RETURN false; END IF;
   IF jsonb_typeof(segment->0) IS DISTINCT FROM 'number' OR jsonb_typeof(segment->1) IS DISTINCT FROM 'number' THEN RETURN false; END IF;
   IF (segment->>0)::float8>covered+1 OR (segment->>1)::float8<=(segment->>0)::float8 THEN RETURN false; END IF;
   covered:=greatest(covered,(segment->>1)::float8);
  END LOOP;
  RETURN covered>=p_duration-1;
 END IF;
 IF jsonb_typeof(p_coverage) NOT IN ('array','null') THEN RETURN false; END IF;
 IF jsonb_typeof(p_cues)<>'array' THEN RETURN false; END IF;
 FOR segment IN SELECT value FROM jsonb_array_elements(p_cues) ORDER BY (value->>'start')::float8 LOOP
  IF jsonb_typeof(segment->'start') IS DISTINCT FROM 'number' OR jsonb_typeof(segment->'end') IS DISTINCT FROM 'number' THEN RETURN false; END IF;
  span_start:=greatest(0,(segment->>'start')::float8); span_end:=least(p_duration,(segment->>'end')::float8);
  IF span_end>span_start THEN
   IF lower(regexp_replace(trim(both '[](){} ' from btrim(COALESCE(segment->>'text',''))),'\s+',' ','g')) NOT IN ('no audio','blank_audio','blank audio','silence') THEN has_speech:=true; END IF;
   total_covered:=total_covered+greatest(0,span_end-greatest(span_start,covered));
   covered:=greatest(covered,span_end);
  END IF;
 END LOOP;
 RETURN has_speech AND total_covered/p_duration>=0.95;
EXCEPTION WHEN invalid_text_representation OR numeric_value_out_of_range OR invalid_parameter_value THEN RETURN false;
END;
$$;
-- +goose StatementEnd

UPDATE video_transcripts t
SET analysis_ready = ready.ok
FROM (
    SELECT t2.id, rewind_transcript_analysis_ready(t2.coverage, t2.cues, COALESCE(v.duration_seconds, 0)) AS ok
    FROM video_transcripts t2
    JOIN videos v ON v.id = t2.video_id
) ready
WHERE t.id = ready.id AND t.analysis_ready IS DISTINCT FROM ready.ok;
