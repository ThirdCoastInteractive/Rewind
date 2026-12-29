-- +goose Up
CREATE TABLE speaker_match_rejections (
    video_id UUID NOT NULL REFERENCES videos(id) ON DELETE CASCADE,
    source_fingerprint TEXT NOT NULL CHECK (source_fingerprint <> ''),
    turn_hash TEXT NOT NULL CHECK (turn_hash <> ''),
    speaker TEXT NOT NULL CHECK (speaker <> ''),
    person_id UUID NOT NULL REFERENCES people(id) ON DELETE CASCADE,
    actor_id UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    rejected_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (video_id, source_fingerprint, turn_hash, speaker, person_id)
);

CREATE INDEX speaker_match_rejections_person_idx
    ON speaker_match_rejections (person_id, rejected_at DESC);

CREATE TABLE speaker_match_proposals (
    video_id UUID NOT NULL REFERENCES videos(id) ON DELETE CASCADE,
    source_fingerprint TEXT NOT NULL CHECK (source_fingerprint <> ''),
    turn_hash TEXT NOT NULL CHECK (turn_hash <> ''),
    speaker TEXT NOT NULL CHECK (speaker <> ''),
    person_id UUID NOT NULL REFERENCES people(id) ON DELETE CASCADE,
    person_name TEXT NOT NULL DEFAULT '',
    score DOUBLE PRECISION NOT NULL CHECK (score >= -1 AND score <= 1),
    runner_up_person_id UUID REFERENCES people(id) ON DELETE SET NULL,
    runner_up_name TEXT NOT NULL DEFAULT '',
    runner_up_score DOUBLE PRECISION CHECK (runner_up_score IS NULL OR (runner_up_score >= -1 AND runner_up_score <= 1)),
    margin DOUBLE PRECISION NOT NULL CHECK (margin >= 0 AND margin <= 2),
    speech_seconds DOUBLE PRECISION NOT NULL CHECK (speech_seconds >= 0),
    snippets JSONB NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(snippets) = 'array'),
    model_fingerprint TEXT NOT NULL CHECK (model_fingerprint <> ''),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (video_id, source_fingerprint, turn_hash, speaker, person_id)
);

CREATE INDEX speaker_match_proposals_review_idx
    ON speaker_match_proposals (person_id, updated_at DESC);

-- +goose Down
DROP TABLE IF EXISTS speaker_match_proposals;
DROP TABLE IF EXISTS speaker_match_rejections;
