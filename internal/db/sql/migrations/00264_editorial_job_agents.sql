-- +goose Up
-- Clipping assignments have owner_id for authorization. Record the originating
-- editor separately from workers that later acquire individual task leases.
ALTER TABLE editorial_jobs ADD COLUMN created_by text NOT NULL DEFAULT 'unknown';
ALTER TABLE editorial_jobs ALTER COLUMN created_by SET DEFAULT 'manual';

-- +goose Down
ALTER TABLE editorial_jobs DROP COLUMN created_by;
