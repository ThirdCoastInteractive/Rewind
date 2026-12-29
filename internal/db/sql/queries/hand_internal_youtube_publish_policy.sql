-- Queries moved out of internal/youtube/publish_policy.go.
-- The SQL text matches the previous Go statement.

-- source: inline:Publish
-- name: PublishPolicyPublish :exec
UPDATE youtube_uploads SET last_error=$3,updated_at=now() WHERE export_kind=$1 AND export_id=$2 AND status='uploaded';
