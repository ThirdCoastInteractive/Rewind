-- +goose Up
ALTER TABLE agent_activity_sessions ADD COLUMN profile jsonb NOT NULL DEFAULT '{}';
ALTER TABLE agent_activity_sessions ADD COLUMN profile_updated_at timestamptz;
ALTER TABLE agent_activity_events ADD COLUMN profile jsonb NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE agent_activity_events DROP COLUMN profile;
ALTER TABLE agent_activity_sessions DROP COLUMN profile_updated_at;
ALTER TABLE agent_activity_sessions DROP COLUMN profile;
