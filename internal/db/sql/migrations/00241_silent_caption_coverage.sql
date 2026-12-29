-- +goose Up
-- A checked span with no recognized speech still covers that part of the file.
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
   IF jsonb_typeof(segment)<>'array' THEN RETURN false; END IF;
   IF jsonb_array_length(segment)<>2 AND NOT (
       jsonb_array_length(segment)=3 AND segment->>2 IS NOT DISTINCT FROM 'empty'
   ) THEN RETURN false; END IF;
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

-- Refresh the stored readiness bit for rows written before tagged spans counted.
UPDATE video_transcripts t
SET analysis_ready = rewind_transcript_analysis_ready(t.coverage, t.cues, v.duration_seconds)
FROM videos v
WHERE v.id = t.video_id AND jsonb_typeof(t.coverage) = 'array'
  AND t.coverage @? '$[*][2] ? (@ == "empty")'
  AND t.analysis_ready IS DISTINCT FROM rewind_transcript_analysis_ready(t.coverage, t.cues, v.duration_seconds);

-- +goose Down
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

-- Refresh the stored readiness bit for rows written before tagged spans counted.
UPDATE video_transcripts t
SET analysis_ready = rewind_transcript_analysis_ready(t.coverage, t.cues, v.duration_seconds)
FROM videos v
WHERE v.id = t.video_id AND jsonb_typeof(t.coverage) = 'array'
  AND t.coverage @? '$[*][2] ? (@ == "empty")'
  AND t.analysis_ready IS DISTINCT FROM rewind_transcript_analysis_ready(t.coverage, t.cues, v.duration_seconds);
