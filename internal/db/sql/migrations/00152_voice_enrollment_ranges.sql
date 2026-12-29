-- +goose Up
ALTER TABLE voice_profile_references
    ADD COLUMN sample_start_seconds DOUBLE PRECISION NOT NULL DEFAULT 0 CHECK (sample_start_seconds >= 0),
    ADD COLUMN sample_end_seconds DOUBLE PRECISION CHECK (sample_end_seconds IS NULL OR sample_end_seconds > sample_start_seconds),
    ADD COLUMN sample_spans JSONB NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(sample_spans) = 'array');
ALTER TABLE voice_profile_references DROP CONSTRAINT IF EXISTS voice_profile_references_profile_id_video_id_source_fingerp_key;
ALTER TABLE voice_profile_references DROP CONSTRAINT IF EXISTS voice_profile_references_profile_id_video_id_source_fingerprint_turn_hash_speaker_key;
CREATE UNIQUE INDEX voice_profile_references_range_uidx ON voice_profile_references
    (profile_id, video_id, source_fingerprint, turn_hash, speaker, sample_start_seconds, sample_end_seconds) NULLS NOT DISTINCT;

-- +goose Down
DO $$ BEGIN
    IF EXISTS (
        SELECT 1 FROM voice_profile_references
        GROUP BY profile_id, video_id, source_fingerprint, turn_hash, speaker
        HAVING COUNT(*) > 1
    ) THEN
        RAISE EXCEPTION 'cannot roll back voice enrollment ranges while distinct ranges exist';
    END IF;
END $$;
DROP INDEX IF EXISTS voice_profile_references_range_uidx;
ALTER TABLE voice_profile_references
    ADD CONSTRAINT voice_profile_references_profile_id_video_id_source_fingerp_key
    UNIQUE (profile_id, video_id, source_fingerprint, turn_hash, speaker);
ALTER TABLE voice_profile_references DROP COLUMN sample_spans, DROP COLUMN sample_end_seconds, DROP COLUMN sample_start_seconds;
