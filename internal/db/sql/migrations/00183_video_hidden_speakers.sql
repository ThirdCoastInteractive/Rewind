-- +goose Up
CREATE TABLE video_hidden_speakers (
    video_id uuid NOT NULL REFERENCES videos(id) ON DELETE CASCADE,
    source_fingerprint text NOT NULL,
    turn_hash text NOT NULL,
    speaker text NOT NULL CHECK (length(trim(speaker)) > 0),
    hidden_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (video_id, source_fingerprint, turn_hash, speaker)
);

-- +goose Down
DROP TABLE IF EXISTS video_hidden_speakers;
