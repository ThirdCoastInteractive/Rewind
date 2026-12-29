-- Queries moved out of internal/mcp/agent_status.go.
-- The SQL text matches the previous Go statement.

-- source: inline:setAgentStatus
-- name: AgentStatusSetAgentStatus :one
UPDATE agent_activity_sessions SET profile=profile || $1::jsonb,profile_updated_at=now()
WHERE id=$2 AND user_id=$3 AND tenant_id IS NOT DISTINCT FROM $4::uuid RETURNING profile;
