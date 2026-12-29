-- +goose Up
-- A queued export can wait on text-preserving alignment without occupying an encoder.
-- hold_reason empty means the row is eligible. depends_on is the ml_jobs id, when one exists.
ALTER TABLE stitch_jobs ADD COLUMN IF NOT EXISTS hold_reason text NOT NULL DEFAULT '';
ALTER TABLE stitch_jobs ADD COLUMN IF NOT EXISTS depends_on uuid;

-- +goose Down
ALTER TABLE stitch_jobs DROP COLUMN IF EXISTS depends_on;
ALTER TABLE stitch_jobs DROP COLUMN IF EXISTS hold_reason;
