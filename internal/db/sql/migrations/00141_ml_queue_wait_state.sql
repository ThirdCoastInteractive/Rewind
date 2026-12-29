-- +goose Up
ALTER TABLE ml_jobs
    ADD COLUMN wait_reason TEXT NOT NULL DEFAULT '',
    ADD COLUMN parked_by_runtime TEXT NOT NULL DEFAULT '',
    ADD COLUMN attempt_cap_count INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN transport_failures INTEGER NOT NULL DEFAULT 0;

ALTER TABLE ml_runtime_health
    ADD COLUMN down_ticks INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN down_since TIMESTAMPTZ;

-- +goose Down
ALTER TABLE ml_runtime_health
    DROP COLUMN down_since,
    DROP COLUMN down_ticks;
ALTER TABLE ml_jobs
    DROP COLUMN transport_failures,
    DROP COLUMN attempt_cap_count,
    DROP COLUMN parked_by_runtime,
    DROP COLUMN wait_reason;
