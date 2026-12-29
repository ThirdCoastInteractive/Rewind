-- Queries moved out of cmd/web/handlers/content/library_scope.go.
-- The SQL text matches the previous Go statement.

-- source: inline:stitchProjectsEmpty
-- name: LibraryScopeStitchProjectsEmpty :one
SELECT EXISTS(SELECT 1 FROM stitch_projects WHERE created_by=$1 AND archived_at IS NULL);
