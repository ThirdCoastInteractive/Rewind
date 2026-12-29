-- +goose Up
CREATE TABLE agent_activity_sessions (
 id text PRIMARY KEY,
 user_id uuid NOT NULL REFERENCES users(id),
 tenant_id uuid,
 client text NOT NULL,
 active_calls integer NOT NULL DEFAULT 0,
 started_at timestamptz NOT NULL DEFAULT now(),
 last_seen_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX agent_activity_sessions_owner ON agent_activity_sessions(user_id,last_seen_at DESC);
CREATE INDEX agent_activity_sessions_tenant ON agent_activity_sessions(tenant_id,last_seen_at DESC);
CREATE TABLE agent_activity_events (
 id bigserial PRIMARY KEY,
 session_id text NOT NULL REFERENCES agent_activity_sessions(id),
 call_id uuid NOT NULL,
 tool text NOT NULL,
 status text NOT NULL CHECK(status IN ('started','completed','failed','interrupted')),
 duration_ms bigint NOT NULL DEFAULT 0,
 resources jsonb NOT NULL DEFAULT '{}',
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX agent_activity_events_session ON agent_activity_events(session_id,id DESC);
CREATE INDEX agent_activity_events_call ON agent_activity_events(call_id,id DESC);
CREATE INDEX agent_activity_events_failures ON agent_activity_events(session_id,id DESC) WHERE status='failed';

-- +goose Down
DROP TABLE agent_activity_events;
DROP TABLE agent_activity_sessions;
