-- +goose Up
-- A manual span the transcribe, context, and speaker passes leave alone.
-- The start moves from episode to episode, so the range is stored per video.
CREATE TABLE video_processing_deadzones (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    video_id uuid NOT NULL REFERENCES videos(id) ON DELETE CASCADE,
    start_seconds double precision NOT NULL,
    end_seconds double precision NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (start_seconds >= 0),
    CHECK (end_seconds > start_seconds)
);

CREATE INDEX video_processing_deadzones_video_idx
    ON video_processing_deadzones (video_id, start_seconds);

-- +goose Down
DROP TABLE IF EXISTS video_processing_deadzones;
