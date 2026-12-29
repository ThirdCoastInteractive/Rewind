-- Queries moved out of cmd/web/handlers/admin/database.go.
-- The SQL text matches the previous Go statement.

-- source: activitySQL
-- name: Activity :many
SELECT COALESCE(state, '(none)') AS state, count(*)::bigint
FROM pg_stat_activity
GROUP BY state
ORDER BY count(*) DESC;

-- source: extensionSQL
-- name: Extension :one
SELECT EXISTS(SELECT 1 FROM pg_extension WHERE extname = 'pg_stat_statements');

-- source: statsResetSQL
-- name: StatsReset :one
SELECT stats_reset FROM pg_stat_statements_info;

-- source: resetStatementsSQL
-- name: ResetStatements :many
SELECT pg_stat_statements_reset();
