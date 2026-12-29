-- +goose Up
-- Outbound webhooks for the clipping pipeline. The secret signs deliveries
-- and is never returned by list queries. auto_clip also subscribes the URL
-- to video.ready_for_clipping.
CREATE TABLE webhooks (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    url              TEXT NOT NULL,
    event_types      TEXT[] NOT NULL DEFAULT '{*}',
    filter           JSONB NOT NULL DEFAULT '{}'::jsonb,
    active           BOOLEAN NOT NULL DEFAULT TRUE,
    description      TEXT NOT NULL DEFAULT '',
    secret           TEXT NOT NULL,
    failure_streak   INTEGER NOT NULL DEFAULT 0,
    disabled_reason  TEXT NOT NULL DEFAULT '',
    auto_clip        BOOLEAN NOT NULL DEFAULT FALSE,
    CONSTRAINT webhooks_url_https CHECK (url ~ '^https://')
);

CREATE TABLE webhook_deliveries (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    webhook_id       UUID NOT NULL REFERENCES webhooks(id) ON DELETE CASCADE,
    event_id         UUID NOT NULL REFERENCES domain_events(id) ON DELETE CASCADE,
    status           TEXT NOT NULL DEFAULT 'pending',
    attempt          INTEGER NOT NULL DEFAULT 0,
    response_code    INTEGER,
    latency_ms       INTEGER,
    next_attempt_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_error       TEXT NOT NULL DEFAULT '',
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (webhook_id, event_id),
    CONSTRAINT webhook_deliveries_status_check CHECK (status IN ('pending', 'succeeded', 'failed', 'dead'))
);

CREATE INDEX webhook_deliveries_due_idx
    ON webhook_deliveries (next_attempt_at)
    WHERE status IN ('pending', 'failed');

-- Channel OAuth for publish_export_to_youtube. client_secret and refresh_token
-- stay in this table and are not selected by list queries.
CREATE TABLE youtube_accounts (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    label          TEXT NOT NULL DEFAULT '',
    channel_id     UUID REFERENCES channels(id) ON DELETE SET NULL,
    client_id      TEXT NOT NULL,
    client_secret  TEXT NOT NULL,
    refresh_token  TEXT NOT NULL DEFAULT '',
    active         BOOLEAN NOT NULL DEFAULT TRUE
);

-- Remember whether a watched channel was live so the next scan can emit
-- live.ended. An empty live_url means the last scan was not live.
ALTER TABLE watched_channels
    ADD COLUMN live_url TEXT NOT NULL DEFAULT '',
    ADD COLUMN live_started_at TIMESTAMPTZ;

-- +goose Down
ALTER TABLE watched_channels
    DROP COLUMN IF EXISTS live_started_at,
    DROP COLUMN IF EXISTS live_url;
DROP TABLE IF EXISTS youtube_accounts;
DROP TABLE IF EXISTS webhook_deliveries;
DROP TABLE IF EXISTS webhooks;
