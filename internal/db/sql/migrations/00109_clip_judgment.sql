-- +goose Up
ALTER TABLE ml_jobs DROP CONSTRAINT IF EXISTS ml_jobs_kind_check;
ALTER TABLE ml_jobs ADD CONSTRAINT ml_jobs_kind_check CHECK (
    kind IN ('transcribe','refine_boundaries','context_windows','visual_index','face_index',
             'comment_classify','speech_tone','diarize','audio_events','clip_judgment')
);

CREATE TABLE context_window_analyses (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    window_id UUID NOT NULL REFERENCES context_windows(id) ON DELETE CASCADE,
    input_hash TEXT NOT NULL,
    evidence_fingerprint TEXT NOT NULL,
    transcript_hash TEXT NOT NULL,
    transcript_version BIGINT NOT NULL,
    provider TEXT NOT NULL CHECK (provider IN ('ollama', 'jev')),
    model_digest TEXT NOT NULL,
    model_identity TEXT NOT NULL DEFAULT '',
    rubric_version TEXT NOT NULL,
    start_ts DOUBLE PRECISION NOT NULL CHECK (start_ts >= 0 AND start_ts < 'Infinity'::float8),
    end_ts DOUBLE PRECISION NOT NULL CHECK (end_ts > start_ts AND end_ts - start_ts <= 45 AND end_ts < 'Infinity'::float8),
    features JSONB NOT NULL DEFAULT '{}'::jsonb,
    judgments JSONB NOT NULL DEFAULT '{}'::jsonb,
    policy_version TEXT NOT NULL,
    rank DOUBLE PRECISION NOT NULL DEFAULT 0 CHECK (rank >= 0 AND rank <= 1),
    status TEXT NOT NULL CHECK (status IN ('processing', 'succeeded', 'failed', 'stale')),
    error TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (window_id, input_hash, provider, model_digest, rubric_version)
);

CREATE INDEX context_window_analyses_current
    ON context_window_analyses (window_id, status, updated_at DESC);

-- +goose Down
-- Leave the ML job kind check widened so queued clip_judgment and audio_events jobs stay valid.
DROP TABLE IF EXISTS context_window_analyses;



