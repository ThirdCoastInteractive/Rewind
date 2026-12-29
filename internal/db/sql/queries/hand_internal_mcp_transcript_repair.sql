-- Queries moved out of internal/mcp/transcript_repair.go.
-- The SQL text matches the previous Go statement.

-- source: inline:repairTranscriptWords
-- name: TranscriptRepairRepairTranscriptWords :one
SELECT EXISTS(SELECT 1 FROM users WHERE id=$1 AND role='admin');
