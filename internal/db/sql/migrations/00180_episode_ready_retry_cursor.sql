-- +goose Up
-- Rotate the bounded retry sweep so incomplete/temporarily failing early rows
-- cannot starve later completed episodes.
ALTER TABLE episode_ready_settings ADD COLUMN retry_after_id uuid;

-- +goose Down
ALTER TABLE episode_ready_settings DROP COLUMN retry_after_id;
