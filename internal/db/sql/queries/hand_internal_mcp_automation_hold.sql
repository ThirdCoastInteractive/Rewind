-- Queries moved out of internal/mcp/automation_hold.go.
-- The SQL text matches the previous Go statement.

-- source: inline:loadHold
-- name: AutomationHoldLoadHold :one
SELECT automation_hold FROM videos WHERE id = $1;

-- source: inline:saveHold
-- name: AutomationHoldSaveHold :execrows
UPDATE videos SET automation_hold = $2::jsonb, updated_at = NOW() WHERE id = $1;
