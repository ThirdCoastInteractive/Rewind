-- +goose Up
CREATE TABLE extension_marks (
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    video_id UUID NOT NULL REFERENCES videos(id) ON DELETE CASCADE,
    start_ms BIGINT NOT NULL,
    end_ms BIGINT NOT NULL,
    clip_id UUID NULL REFERENCES clips(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT extension_marks_valid_range CHECK (start_ms >= 0 AND end_ms > start_ms),
    CONSTRAINT extension_marks_dedup UNIQUE (user_id, video_id, start_ms, end_ms)
);

-- +goose Down
DROP TABLE IF EXISTS extension_marks;
