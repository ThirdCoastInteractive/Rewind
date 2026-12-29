-- +goose Up
-- Channel calendar, collaboration, and recurring series.
-- Archive source channels stay in channels. This table is the YouTube destination.

ALTER TABLE creators
    ADD COLUMN IF NOT EXISTS export_censor BOOLEAN NOT NULL DEFAULT true;

CREATE TABLE publish_channels (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL,
    youtube_channel_id text NOT NULL DEFAULT '',
    tz text NOT NULL DEFAULT 'America/Chicago',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX publish_channels_name_idx ON publish_channels (lower(name));

CREATE TABLE cadence_rules (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    channel_id uuid NOT NULL REFERENCES publish_channels(id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('short', 'long')),
    days_of_week int[] NOT NULL,
    start_time time NOT NULL DEFAULT '08:00',
    end_time time NOT NULL DEFAULT '23:00',
    interval_min int NOT NULL DEFAULT 60,
    interval_max_min int NOT NULL DEFAULT 90,
    fixed_times time[] ,
    enabled boolean NOT NULL DEFAULT true
);

CREATE TABLE show_air_rules (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    show_id uuid NOT NULL,
    days_of_week int[] NOT NULL,
    start_time time NOT NULL,
    end_earliest time NOT NULL,
    end_latest time NOT NULL,
    clip_days int[] NOT NULL DEFAULT '{}'
);

CREATE TABLE calendar_items (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    channel_id uuid NOT NULL REFERENCES publish_channels(id) ON DELETE CASCADE,
    project_id uuid,
    kind text NOT NULL DEFAULT 'long' CHECK (kind IN ('short', 'long')),
    show_id uuid,
    title text NOT NULL DEFAULT '',
    thumbnail_url text NOT NULL DEFAULT '',
    youtube_video_id text,
    status text NOT NULL DEFAULT 'planned' CHECK (status IN ('planned', 'scheduled', 'published', 'failed')),
    publish_at timestamptz,
    locked boolean NOT NULL DEFAULT false,
    duplicate_of uuid,
    human_locked boolean NOT NULL DEFAULT false,
    locked_by text NOT NULL DEFAULT '',
    locked_at timestamptz,
    lock_reason text NOT NULL DEFAULT '',
    last_moved_by text NOT NULL DEFAULT '',
    human_pinned_publish_at timestamptz,
    version int NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX calendar_items_one_project_idx
    ON calendar_items (project_id)
    WHERE project_id IS NOT NULL AND status <> 'failed';
CREATE INDEX calendar_items_publish_idx ON calendar_items (channel_id, publish_at);

CREATE TABLE upload_quotas (
    channel_id uuid NOT NULL REFERENCES publish_channels(id) ON DELETE CASCADE,
    day date NOT NULL,
    uploads_used int NOT NULL DEFAULT 0,
    limit_hit_at timestamptz,
    resets_at timestamptz NOT NULL,
    PRIMARY KEY (channel_id, day)
);

CREATE TABLE slot_locks (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    channel_id uuid NOT NULL REFERENCES publish_channels(id) ON DELETE CASCADE,
    start_at timestamptz NOT NULL,
    end_at timestamptz NOT NULL,
    kind text,
    reason text NOT NULL DEFAULT '',
    created_by text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (end_at > start_at)
);
CREATE INDEX slot_locks_window_idx ON slot_locks (channel_id, start_at, end_at);

CREATE TABLE series (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    channel_id uuid NOT NULL REFERENCES publish_channels(id) ON DELETE CASCADE,
    name text NOT NULL,
    status text NOT NULL DEFAULT 'proposed' CHECK (status IN ('proposed', 'active', 'paused', 'ended')),
    human_locked boolean NOT NULL DEFAULT false,
    lock_reason text NOT NULL DEFAULT '',
    proposed_by text NOT NULL DEFAULT '',
    confirmed_by text,
    version int NOT NULL DEFAULT 1,
    rrule text NOT NULL,
    format text NOT NULL CHECK (format IN ('short', 'long')),
    source text NOT NULL DEFAULT 'approved_projects' CHECK (source IN ('approved_projects', 'timeline')),
    filter jsonb NOT NULL DEFAULT '{}'::jsonb,
    title_template text NOT NULL DEFAULT '',
    description_template text NOT NULL DEFAULT '',
    playlist_id text NOT NULL DEFAULT '',
    tags text[] NOT NULL DEFAULT '{}',
    thumbnail_style text NOT NULL DEFAULT '',
    end_screen jsonb NOT NULL DEFAULT '{}'::jsonb,
    lead_time_h int NOT NULL DEFAULT 24,
    censor boolean NOT NULL DEFAULT true,
    pending_patch jsonb,
    pending_scope text NOT NULL DEFAULT '',
    pending_from uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE series_occurrences (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    series_id uuid NOT NULL REFERENCES series(id) ON DELETE CASCADE,
    scheduled_at timestamptz NOT NULL,
    original_at timestamptz NOT NULL,
    state text NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'filled', 'skipped', 'published', 'failed')),
    calendar_item_id uuid,
    project_id uuid,
    build_project_id uuid,
    overridden boolean NOT NULL DEFAULT false,
    override_fields jsonb NOT NULL DEFAULT '{}'::jsonb,
    human_pinned boolean NOT NULL DEFAULT false,
    human_locked boolean NOT NULL DEFAULT false,
    need_emitted boolean NOT NULL DEFAULT false,
    version int NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX series_occurrences_original_idx ON series_occurrences (series_id, original_at);
CREATE INDEX series_occurrences_when_idx ON series_occurrences (scheduled_at);

CREATE TABLE calendar_flags (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    calendar_item_id uuid REFERENCES calendar_items(id) ON DELETE CASCADE,
    occurrence_id uuid REFERENCES series_occurrences(id) ON DELETE CASCADE,
    series_id uuid REFERENCES series(id) ON DELETE CASCADE,
    reason text NOT NULL DEFAULT '',
    target_from timestamptz,
    target_to timestamptz,
    status text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'claimed', 'resolved', 'dismissed')),
    created_by text NOT NULL DEFAULT '',
    claimed_by text NOT NULL DEFAULT '',
    resolution_note text NOT NULL DEFAULT '',
    resolved_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX calendar_flags_status_idx ON calendar_flags (status, created_at DESC);

CREATE TABLE calendar_feedback (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    target_type text NOT NULL CHECK (target_type IN ('item', 'slot', 'day', 'occurrence', 'series')),
    target_ref text NOT NULL,
    channel_id uuid REFERENCES publish_channels(id) ON DELETE CASCADE,
    author text NOT NULL,
    body text NOT NULL,
    parent_id uuid REFERENCES calendar_feedback(id) ON DELETE CASCADE,
    status text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'acked', 'resolved')),
    acked_by text[] NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX calendar_feedback_target_idx ON calendar_feedback (channel_id, target_type, target_ref, created_at);

CREATE TABLE calendar_activity (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    ts timestamptz NOT NULL DEFAULT now(),
    actor text NOT NULL,
    action text NOT NULL,
    target_type text NOT NULL DEFAULT '',
    target_ref text NOT NULL DEFAULT '',
    before jsonb NOT NULL DEFAULT '{}'::jsonb,
    after jsonb NOT NULL DEFAULT '{}'::jsonb,
    note text NOT NULL DEFAULT ''
);
CREATE INDEX calendar_activity_ts_idx ON calendar_activity (ts, id);
CREATE INDEX calendar_activity_target_idx ON calendar_activity (target_ref, ts DESC);

INSERT INTO publish_channels (name, tz)
VALUES ('My channel', 'America/Chicago');

INSERT INTO cadence_rules (channel_id, kind, days_of_week, start_time, end_time, interval_min, interval_max_min, fixed_times, enabled)
SELECT id, 'short', ARRAY[1,2,3,4,5,6,7], '08:00', '23:00', 60, 90, NULL, true
FROM publish_channels WHERE name = 'My channel'
AND NOT EXISTS (
    SELECT 1 FROM cadence_rules r WHERE r.channel_id = publish_channels.id AND r.kind = 'short'
);

INSERT INTO cadence_rules (channel_id, kind, days_of_week, start_time, end_time, interval_min, interval_max_min, fixed_times, enabled)
SELECT id, 'long', ARRAY[1,2,3,4,5,6,7], '09:00', '21:00', 60, 60, ARRAY['09:00','12:00','15:00','18:00','21:00']::time[], true
FROM publish_channels WHERE name = 'My channel'
AND NOT EXISTS (
    SELECT 1 FROM cadence_rules r WHERE r.channel_id = publish_channels.id AND r.kind = 'long'
);

-- +goose Down
DROP TABLE IF EXISTS calendar_activity;
DROP TABLE IF EXISTS calendar_feedback;
DROP TABLE IF EXISTS calendar_flags;
DROP TABLE IF EXISTS series_occurrences;
DROP TABLE IF EXISTS series;
DROP TABLE IF EXISTS slot_locks;
DROP TABLE IF EXISTS upload_quotas;
DROP TABLE IF EXISTS calendar_items;
DROP TABLE IF EXISTS show_air_rules;
DROP TABLE IF EXISTS cadence_rules;
DROP TABLE IF EXISTS publish_channels;
ALTER TABLE creators DROP COLUMN IF EXISTS export_censor;
