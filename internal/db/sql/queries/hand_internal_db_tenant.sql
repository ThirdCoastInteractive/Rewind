-- Queries moved out of internal/db/tenant.go.
-- The SQL text matches the previous Go statement.

-- source: setVideoTenantID
-- name: SetVideoTenantIDQuery :exec
UPDATE videos SET tenant_id = $1 WHERE id = $2;
