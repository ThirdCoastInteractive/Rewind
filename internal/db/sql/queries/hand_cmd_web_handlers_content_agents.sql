-- Queries moved out of cmd/web/handlers/content/agents.go.
-- The SQL text matches the previous Go statement.

-- source: inline:loadAgentActivity
-- name: AgentsLoadAgentActivity :many
SELECT s.id,s.client,s.last_seen_at,
 CASE WHEN s.last_seen_at<now()-interval '45 seconds' THEN 'unknown'
 WHEN s.active_calls>0 THEN 'running' ELSE 'idle' END,
 COALESCE(active.tool,''),COALESCE((EXTRACT(EPOCH FROM now()-active.created_at)*1000)::bigint,0),s.profile,COALESCE(to_char(s.profile_updated_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS"Z"'),'')
 FROM (SELECT * FROM agent_activity_sessions WHERE ($2 OR user_id=$1) AND tenant_id IS NOT DISTINCT FROM NULLIF($3,'')::uuid ORDER BY last_seen_at DESC LIMIT 30) s
 LEFT JOIN LATERAL (SELECT e.tool,e.created_at FROM agent_activity_events e
 WHERE s.active_calls>0 AND s.last_seen_at>=now()-interval '45 seconds' AND e.session_id=s.id AND e.status='started'
 AND NOT EXISTS(SELECT 1 FROM agent_activity_events finished WHERE finished.call_id=e.call_id AND finished.status<>'started')
 ORDER BY e.id DESC LIMIT 1) active ON true ORDER BY s.last_seen_at DESC;

-- source: inline:loadAgentActivity
-- name: AgentsLoadAgentActivity2 :many
-- Keep both cursor directions index-ordered even in a generic prepared plan.
-- Explicit NULL handling lets PostgreSQL estimate the unscoped session count.
WITH visible AS NOT MATERIALIZED (
 SELECT e.id,e.session_id,e.tool,e.status,e.duration_ms,e.created_at,e.resources,e.profile
 FROM agent_activity_events e JOIN agent_activity_sessions s ON s.id=e.session_id
 WHERE ($2 OR s.user_id=$1) AND ($3='' OR e.session_id=$3) AND ($4='' OR e.status=$4)
   AND e.id <= CASE WHEN $5::bigint>0 THEN $5-1 ELSE 9223372036854775807 END
   AND ((NULLIF($6,'') IS NULL AND s.tenant_id IS NULL) OR s.tenant_id=NULLIF($6,'')::uuid)
)
SELECT page.* FROM (
 (SELECT * FROM visible WHERE $7::bigint<=0 ORDER BY id DESC LIMIT 50)
 UNION ALL
 (SELECT * FROM visible WHERE $7::bigint>0 AND id>$7 ORDER BY id ASC LIMIT 50)
) page
ORDER BY CASE WHEN $7::bigint>0 THEN page.id END ASC,page.id DESC;

-- source: inline:loadBuiltinAgentSessions
-- name: AgentsLoadBuiltinAgentSessions :many
SELECT id::text,status,updated_at FROM agent_runs WHERE ($2 OR user_id=$1) ORDER BY created_at DESC LIMIT 10;
