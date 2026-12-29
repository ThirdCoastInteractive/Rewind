-- +goose Up
-- Per-video pause for asset catchup, transcription, and diarization.
-- {} means nothing is held. Readers treat kinds "all" as every kind.
ALTER TABLE videos
    ADD COLUMN automation_hold JSONB NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE videos DROP COLUMN IF EXISTS automation_hold;
