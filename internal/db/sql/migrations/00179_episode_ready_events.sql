-- +goose Up
-- Eligibility is set only when a media file is successfully archived after
-- this migration. Historical transcript retries do not create eligibility.
ALTER TABLE videos ADD COLUMN episode_ready_eligible_at timestamptz;

-- The bounded retry sweep uses this cutover to recover an eligibility update
-- that failed during archive without treating old library rows as new episodes.
CREATE TABLE episode_ready_settings (
    singleton boolean PRIMARY KEY DEFAULT TRUE CHECK (singleton),
    eligible_after timestamptz NOT NULL DEFAULT NOW()
);
INSERT INTO episode_ready_settings(singleton) VALUES (TRUE);

CREATE UNIQUE INDEX domain_events_episode_ready_video_uidx
    ON domain_events (video_id)
    WHERE type = 'episode.ready' AND video_id IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS domain_events_episode_ready_video_uidx;
DROP TABLE IF EXISTS episode_ready_settings;
ALTER TABLE videos DROP COLUMN IF EXISTS episode_ready_eligible_at;
