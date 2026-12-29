-- Queries moved out of internal/mcp/activity.go.
-- The SQL text matches the previous Go statement.

-- source: inline:activityMiddleware
-- name: ActivityActivityMiddleware :execrows
INSERT INTO agent_activity_sessions(id,user_id,tenant_id,client,active_calls) VALUES($1,$2,$3,$4,1)
    ON CONFLICT(id) DO UPDATE SET last_seen_at=now(),active_calls=agent_activity_sessions.active_calls+1 WHERE agent_activity_sessions.user_id=EXCLUDED.user_id AND agent_activity_sessions.tenant_id IS NOT DISTINCT FROM EXCLUDED.tenant_id;
