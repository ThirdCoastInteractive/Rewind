-- +goose Up
-- Outcome of the export-time curse-word filter: aligned beeps, cue fallback, and skips.
ALTER TABLE stitch_jobs
    ADD COLUMN IF NOT EXISTS censor_result JSONB;

-- +goose Down
ALTER TABLE stitch_jobs DROP COLUMN IF EXISTS censor_result;
