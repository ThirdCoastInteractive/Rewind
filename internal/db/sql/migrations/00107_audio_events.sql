-- +goose Up
CREATE TABLE audio_event_sets (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    video_id UUID NOT NULL REFERENCES videos(id) ON DELETE CASCADE,
    source_fingerprint TEXT NOT NULL,
    model_digest TEXT NOT NULL,
    config_hash TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('succeeded', 'failed')),
    coverage JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE(video_id, source_fingerprint, model_digest, config_hash)
);

CREATE INDEX audio_event_sets_latest_idx ON audio_event_sets(video_id, created_at DESC);

CREATE TABLE media_events (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    set_id UUID NOT NULL REFERENCES audio_event_sets(id) ON DELETE CASCADE,
    ordinal INTEGER NOT NULL CHECK (ordinal >= 0),
    kind TEXT NOT NULL CHECK (kind IN ('laughter', 'applause')),
    start_ts DOUBLE PRECISION NOT NULL CHECK (start_ts >= 0 AND start_ts < 'Infinity'::double precision),
    end_ts DOUBLE PRECISION NOT NULL CHECK (end_ts > start_ts AND end_ts < 'Infinity'::double precision),
    score_peak DOUBLE PRECISION NOT NULL CHECK (score_peak >= 0 AND score_peak <= 1),
    score_mean DOUBLE PRECISION NOT NULL CHECK (score_mean >= 0 AND score_mean <= score_peak),
    UNIQUE(set_id, ordinal)
);

CREATE INDEX media_events_by_set_time_idx ON media_events(set_id, start_ts);

-- +goose Down
DROP TABLE IF EXISTS media_events;
DROP TABLE IF EXISTS audio_event_sets;
