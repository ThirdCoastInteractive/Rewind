-- +goose Up
ALTER TABLE ml_jobs DROP CONSTRAINT IF EXISTS ml_jobs_kind_check;
ALTER TABLE ml_jobs ADD CONSTRAINT ml_jobs_kind_check CHECK (
    kind IN ('transcribe','refine_boundaries','context_windows','visual_index','face_index',
             'comment_classify','speech_tone','diarize','audio_events','clip_judgment','voice_match')
);

CREATE TABLE voice_profiles (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    creator_id UUID NOT NULL REFERENCES creators(id) ON DELETE CASCADE,
    eligibility TEXT NOT NULL CHECK (eligibility IN ('public_figure', 'consented')),
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    actor_id UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (tenant_id, creator_id)
);

CREATE TABLE voice_profile_references (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    profile_id UUID NOT NULL REFERENCES voice_profiles(id) ON DELETE CASCADE,
    video_id UUID NOT NULL REFERENCES videos(id) ON DELETE CASCADE,
    source_fingerprint TEXT NOT NULL CHECK (source_fingerprint <> ''),
    turn_hash TEXT NOT NULL CHECK (turn_hash <> ''),
    speaker TEXT NOT NULL CHECK (speaker <> ''),
    actor_id UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (profile_id, video_id, source_fingerprint, turn_hash, speaker)
);

CREATE INDEX voice_profile_references_video_idx
    ON voice_profile_references (video_id, source_fingerprint, turn_hash);

CREATE TABLE voice_reference_embeddings (
    reference_id UUID NOT NULL REFERENCES voice_profile_references(id) ON DELETE CASCADE,
    model_fingerprint TEXT NOT NULL CHECK (model_fingerprint <> ''),
    embedding_index INTEGER NOT NULL CHECK (embedding_index >= 0),
    vector_json JSONB NOT NULL CHECK (jsonb_typeof(vector_json) = 'array'),
    sample_count INTEGER NOT NULL CHECK (sample_count >= 0),
    speech_seconds DOUBLE PRECISION NOT NULL CHECK (speech_seconds >= 0),
    PRIMARY KEY (reference_id, model_fingerprint, embedding_index)
);

CREATE INDEX voice_reference_embeddings_model_idx
    ON voice_reference_embeddings (model_fingerprint, reference_id);

CREATE TABLE voice_auto_matches (
    video_id UUID NOT NULL REFERENCES videos(id) ON DELETE CASCADE,
    source_fingerprint TEXT NOT NULL CHECK (source_fingerprint <> ''),
    turn_hash TEXT NOT NULL CHECK (turn_hash <> ''),
    speaker TEXT NOT NULL CHECK (speaker <> ''),
    profile_id UUID NOT NULL REFERENCES voice_profiles(id) ON DELETE CASCADE,
    model_fingerprint TEXT NOT NULL CHECK (model_fingerprint <> ''),
    score DOUBLE PRECISION NOT NULL CHECK (score >= -1 AND score <= 1),
    margin DOUBLE PRECISION NOT NULL CHECK (margin >= 0 AND margin <= 2),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (video_id, source_fingerprint, turn_hash, speaker)
);

-- +goose Down
-- Leave the ML job kind check widened so queued voice_match jobs stay valid.
DROP TABLE IF EXISTS voice_auto_matches;
DROP TABLE IF EXISTS voice_reference_embeddings;
DROP TABLE IF EXISTS voice_profile_references;
DROP TABLE IF EXISTS voice_profiles;
