-- Queries moved out of cmd/web/handlers/common/library_scope.go.
-- The SQL text matches the previous Go statement.

-- source: inline:MineVideosEmpty
-- name: LibraryScopeMineVideosEmpty :one
SELECT EXISTS(SELECT 1 FROM user_videos WHERE user_id=$1 AND removed_at IS NULL);
