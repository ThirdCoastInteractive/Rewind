-- +goose Up
CREATE TABLE stitch_source_layouts (
    video_id UUID PRIMARY KEY REFERENCES videos(id) ON DELETE CASCADE,
    layout JSONB NOT NULL,
    confident BOOLEAN NOT NULL DEFAULT false,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- +goose Down
DROP TABLE IF EXISTS stitch_source_layouts;
