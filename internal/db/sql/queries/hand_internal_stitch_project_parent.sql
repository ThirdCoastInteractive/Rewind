-- Queries moved out of internal/stitch/project_parent.go.
-- The SQL text matches the previous Go statement.

-- source: setParentSQL
-- name: SetParent :execrows
UPDATE stitch_projects
SET parent_project_id = $3, updated_at = NOW()
WHERE id = $1 AND created_by = $2;

-- source: setYouTubeIDSQL
-- name: SetYouTubeID :execrows
UPDATE stitch_projects
SET youtube_video_id = $3, updated_at = NOW()
WHERE id = $1 AND created_by = $2;

-- source: parentOwnerSQL
-- name: ParentOwner :one
SELECT created_by FROM stitch_projects WHERE id = $1 AND archived_at IS NULL;

-- source: lockProjectOwnerSQL
-- name: LockProjectOwner :one
SELECT created_by FROM stitch_projects WHERE id = $1 FOR UPDATE;
