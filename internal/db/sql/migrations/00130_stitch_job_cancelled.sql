-- +goose NO TRANSACTION
-- +goose Up
-- A stitch render can be cancelled without deleting the row or its finished file.
-- ADD VALUE cannot run inside a goose transaction on older Postgres.
ALTER TYPE export_status ADD VALUE IF NOT EXISTS 'cancelled';

-- +goose Down
-- PostgreSQL cannot remove an enum value. 'cancelled' stays in export_status.
