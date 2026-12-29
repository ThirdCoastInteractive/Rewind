-- +goose Up
-- Soft-archive clips. Rows stay. Videos stay.
ALTER TABLE clips ADD COLUMN archived_at TIMESTAMPTZ NULL;

-- +goose Down
ALTER TABLE clips DROP COLUMN IF EXISTS archived_at;
