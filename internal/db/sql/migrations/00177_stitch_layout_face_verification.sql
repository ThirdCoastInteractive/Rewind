-- +goose Up
ALTER TABLE stitch_source_layouts
    ADD COLUMN face_verified BOOLEAN NOT NULL DEFAULT false;

-- This one known bad source layout is intentionally removed. Other historical
-- layouts remain stored but are unverified until face detection confirms them.
DELETE FROM stitch_source_layouts
WHERE video_id = 'b0c659b4-f799-5856-bde0-16f29eac9636'::uuid;

-- +goose Down
ALTER TABLE stitch_source_layouts
    DROP COLUMN IF EXISTS face_verified;
