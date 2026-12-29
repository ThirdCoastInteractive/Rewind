-- +goose NO TRANSACTION
-- +goose Up
-- A censored export waits here until every flagged word has its own time.
-- ADD VALUE cannot run inside a goose transaction on older Postgres.
ALTER TYPE export_status ADD VALUE IF NOT EXISTS 'waiting_alignment';

-- +goose Down
-- PostgreSQL cannot remove an enum value. 'waiting_alignment' stays in export_status.
