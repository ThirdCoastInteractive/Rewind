-- +goose Up
-- Unidentified separated speech is supplementary evidence, never enrollment.
CREATE TABLE overlap_readings (
    video_id uuid PRIMARY KEY REFERENCES videos(id) ON DELETE CASCADE,
    source_fingerprint text NOT NULL,
    turn_hash text NOT NULL,
    readings jsonb NOT NULL CHECK (jsonb_typeof(readings) = 'array')
);
-- +goose Down
DROP TABLE overlap_readings;
