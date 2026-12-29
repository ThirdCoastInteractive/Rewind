-- Queries moved out of internal/ingest/catchup.go.
-- The SQL text matches the previous Go statement.

-- source: inline:runRemoteMasterCatchup
-- name: CatchupRunRemoteMasterCatchup :many
SELECT id::text
		FROM videos
		WHERE video_path LIKE 'org/%'
		  AND (thumbnail_path IS NULL OR btrim(thumbnail_path) = '')
		ORDER BY updated_at ASC
		LIMIT 8;

-- source: inline:readAutomationHold
-- name: CatchupReadAutomationHold :one
SELECT automation_hold FROM videos WHERE id = $1;
