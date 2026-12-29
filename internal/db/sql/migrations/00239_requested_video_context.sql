-- +goose Up
CREATE TABLE requested_video_context (
    video_id uuid PRIMARY KEY REFERENCES videos(id) ON DELETE CASCADE,
    requested_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE requested_video_context;
