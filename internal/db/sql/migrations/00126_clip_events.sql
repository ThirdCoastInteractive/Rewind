-- +goose Up
-- Creator defaults for the auto-clip pipeline. auto_analyze queues work when a
-- file lands. analyses is what that creator needs before clipping. Priority
-- uses the ML queue scale: lower numbers run first. 40 is a just-landed file.
ALTER TABLE creators
    ADD COLUMN auto_analyze BOOLEAN NOT NULL DEFAULT true,
    ADD COLUMN analyze_priority INTEGER NOT NULL DEFAULT 40,
    ADD COLUMN analyses TEXT[] NOT NULL DEFAULT '{transcribe,audio_events,diarize}';

ALTER TABLE creators
    ADD CONSTRAINT creators_analyze_priority_check
    CHECK (analyze_priority >= 1 AND analyze_priority <= 1000);

CREATE TABLE domain_events (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    type       TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    video_id   UUID REFERENCES videos(id) ON DELETE CASCADE,
    data       JSONB NOT NULL DEFAULT '{}'::jsonb
);
CREATE INDEX domain_events_created_idx ON domain_events (created_at, id);
CREATE INDEX domain_events_type_created_idx ON domain_events (type, created_at);
CREATE INDEX domain_events_video_idx ON domain_events (video_id, created_at) WHERE video_id IS NOT NULL;
CREATE UNIQUE INDEX domain_events_ready_video_uidx
    ON domain_events (video_id)
    WHERE type = 'video.ready_for_clipping' AND video_id IS NOT NULL;

-- +goose Down
DROP TABLE IF EXISTS domain_events;
ALTER TABLE creators DROP CONSTRAINT IF EXISTS creators_analyze_priority_check;
ALTER TABLE creators
    DROP COLUMN IF EXISTS analyses,
    DROP COLUMN IF EXISTS analyze_priority,
    DROP COLUMN IF EXISTS auto_analyze;
