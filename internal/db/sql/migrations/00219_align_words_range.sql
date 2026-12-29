-- +goose Up
-- A source window is legal for transcribe and for text-preserving align_words.
-- Every other kind still has to leave both range columns empty.
ALTER TABLE ml_jobs DROP CONSTRAINT IF EXISTS ml_transcription_range;
ALTER TABLE ml_jobs ADD CONSTRAINT ml_transcription_range CHECK (
 (range_start IS NULL AND range_end IS NULL) OR
 (kind IN ('transcribe', 'align_words') AND range_start IS NOT NULL AND range_end IS NOT NULL AND range_start >= 0 AND range_end > range_start AND range_end < 'Infinity'::double precision)
);

-- +goose Down
DELETE FROM ml_jobs WHERE kind = 'align_words' AND range_start IS NOT NULL;
ALTER TABLE ml_jobs DROP CONSTRAINT IF EXISTS ml_transcription_range;
ALTER TABLE ml_jobs ADD CONSTRAINT ml_transcription_range CHECK (
 (range_start IS NULL AND range_end IS NULL) OR
 (kind = 'transcribe' AND range_start IS NOT NULL AND range_end IS NOT NULL AND range_start >= 0 AND range_end > range_start AND range_end < 'Infinity'::double precision)
);
