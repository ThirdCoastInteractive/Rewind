-- +goose Up
-- Acoustic evidence belongs to a particular version of a recording. It is
-- separate from the manual identity of the original diarization track.
CREATE TABLE voice_regions (
    video_id uuid NOT NULL REFERENCES videos(id) ON DELETE CASCADE,
    profile_id uuid NOT NULL REFERENCES voice_profiles(id) ON DELETE CASCADE,
    source_fingerprint text NOT NULL,
    turn_hash text NOT NULL,
    model_fingerprint text NOT NULL,
    regions jsonb NOT NULL CHECK (jsonb_typeof(regions) = 'array'),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (video_id,profile_id)
);
-- +goose Down
DROP TABLE voice_regions;
