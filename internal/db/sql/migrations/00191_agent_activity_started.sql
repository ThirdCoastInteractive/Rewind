-- +goose Up
CREATE INDEX agent_activity_events_started ON agent_activity_events(session_id,id DESC) WHERE status='started';

-- +goose Down
DROP INDEX agent_activity_events_started;
