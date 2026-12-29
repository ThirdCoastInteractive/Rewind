-- +goose Up
-- Provenance for a transcript row. YouTube auto-captions must not be the
-- primary track; catchup uses source to refuse that replacement.
ALTER TABLE video_transcripts
    ADD COLUMN source text NOT NULL DEFAULT 'unknown';

ALTER TABLE video_transcripts
    ADD CONSTRAINT video_transcripts_source_check
    CHECK (source IN ('whisper', 'yt_manual', 'yt_auto', 'upload', 'unknown'));

UPDATE video_transcripts
SET source = 'whisper'
WHERE source = 'unknown'
  AND (
    position('"segments"' in raw) > 0
    OR position('"transcription"' in raw) > 0
    OR (
      jsonb_typeof(cues) = 'array'
      AND EXISTS (
        SELECT 1
        FROM jsonb_array_elements(cues) AS elem
        WHERE COALESCE(elem->>'speaker', '') <> ''
      )
    )
  );

UPDATE video_transcripts
SET source = 'yt_auto'
WHERE source = 'unknown'
  AND jsonb_typeof(cues) = 'array'
  AND jsonb_array_length(cues) > 0
  AND (
    SELECT COUNT(*) FILTER (
      WHERE jsonb_typeof(elem->'start') = 'number'
        AND jsonb_typeof(elem->'end') = 'number'
        AND (elem->>'end')::float8 - (elem->>'start')::float8 < 0.05
    ) > COUNT(*)::float8 / 2.0
    FROM jsonb_array_elements(cues) AS elem
  );

-- +goose Down
ALTER TABLE video_transcripts DROP CONSTRAINT IF EXISTS video_transcripts_source_check;
ALTER TABLE video_transcripts DROP COLUMN IF EXISTS source;
