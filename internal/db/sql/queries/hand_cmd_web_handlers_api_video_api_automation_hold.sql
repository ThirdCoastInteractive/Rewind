-- Queries moved out of cmd/web/handlers/api/video_api/automation_hold.go.
-- The SQL text matches the previous Go statement.

-- source: inline:HandleSetAutomationHold
-- name: AutomationHoldHandleSetAutomationHold :one
SELECT automation_hold FROM videos WHERE id = $1;

-- source: inline:HandleSetAutomationHold
-- name: AutomationHoldHandleSetAutomationHold2 :exec
UPDATE videos SET automation_hold = $2::jsonb, updated_at = NOW() WHERE id = $1;
