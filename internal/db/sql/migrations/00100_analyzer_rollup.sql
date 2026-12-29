-- +goose NO TRANSACTION

-- +goose Up

-- Channel analyzer reads one channel's catalog without touching info JSON.
-- transcript_coverage is also added by 00101 (caption writes). It is created
-- here so the index can INCLUDE it. 00101 Down must not drop the column while
-- videos_channel_analyzer_idx exists; this Down drops the index first.

ALTER TABLE videos
    ADD COLUMN IF NOT EXISTS availability text NOT NULL DEFAULT 'unknown',
    ADD COLUMN IF NOT EXISTS availability_at timestamptz;

ALTER TABLE videos DROP CONSTRAINT IF EXISTS videos_availability_check;
ALTER TABLE videos ADD CONSTRAINT videos_availability_check
    CHECK (availability IN ('public', 'unlisted', 'members_only', 'private', 'deleted', 'missing', 'unknown'));

ALTER TABLE videos ADD COLUMN IF NOT EXISTS transcript_coverage real NOT NULL DEFAULT 0;

CREATE INDEX CONCURRENTLY IF NOT EXISTS videos_channel_analyzer_idx
    ON videos (channel_row_id, upload_date)
    INCLUDE (format, media, view_count, like_count, comment_count, duration_seconds, availability, transcript_coverage);

CREATE TABLE IF NOT EXISTS channel_analyzer (
    channel_id uuid PRIMARY KEY REFERENCES channels(id) ON DELETE CASCADE,
    file_count bigint NOT NULL DEFAULT 0,
    catalog_count bigint NOT NULL DEFAULT 0,
    transcript_count bigint NOT NULL DEFAULT 0,
    chat_video_count bigint NOT NULL DEFAULT 0,
    coverage_sum double precision NOT NULL DEFAULT 0,
    coverage_n bigint NOT NULL DEFAULT 0,
    avail_public bigint NOT NULL DEFAULT 0,
    avail_unlisted bigint NOT NULL DEFAULT 0,
    avail_members_only bigint NOT NULL DEFAULT 0,
    avail_private bigint NOT NULL DEFAULT 0,
    avail_deleted bigint NOT NULL DEFAULT 0,
    avail_missing bigint NOT NULL DEFAULT 0,
    avail_unknown bigint NOT NULL DEFAULT 0,
    uploads_by_month jsonb NOT NULL DEFAULT '{}',
    autopsy jsonb NOT NULL DEFAULT '{}',
    refreshed_at timestamptz,
    dirty_at timestamptz
);

CREATE TABLE IF NOT EXISTS channel_count_weeks (
    channel_id uuid NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
    week_start date NOT NULL,
    video_count bigint NOT NULL DEFAULT 0,
    view_sum bigint NOT NULL DEFAULT 0,
    like_sum bigint NOT NULL DEFAULT 0,
    comment_sum bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (channel_id, week_start)
);

-- +goose Down

DROP INDEX CONCURRENTLY IF EXISTS videos_channel_analyzer_idx;
DROP TABLE IF EXISTS channel_count_weeks;
DROP TABLE IF EXISTS channel_analyzer;
ALTER TABLE videos DROP CONSTRAINT IF EXISTS videos_availability_check;
ALTER TABLE videos DROP COLUMN IF EXISTS availability;
ALTER TABLE videos DROP COLUMN IF EXISTS availability_at;
ALTER TABLE videos DROP COLUMN IF EXISTS transcript_coverage;
