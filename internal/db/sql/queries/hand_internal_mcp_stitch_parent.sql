-- Queries moved out of internal/mcp/stitch_parent.go.
-- The SQL text matches the previous Go statement.

-- source: listShortsWithParentsSQL
-- name: ListShortsWithParents :many
SELECT s.id,
       s.title,
       COALESCE(s.youtube_video_id, ''),
       s.parent_project_id,
       COALESCE(p.title, ''),
       COALESCE(p.youtube_video_id, ''),
       s.updated_at
FROM stitch_projects s
LEFT JOIN stitch_projects p ON p.id = s.parent_project_id
WHERE s.created_by = $1
  AND (
    s.parent_project_id IS NOT NULL
    OR (
      COALESCE(s.document->>'height', '') ~ '^[0-9]+(\.[0-9]+)?$'
      AND COALESCE(s.document->>'width', '') ~ '^[0-9]+(\.[0-9]+)?$'
      AND (s.document->>'height')::float8 > (s.document->>'width')::float8
      AND (s.document->>'width')::float8 > 0
    )
  )
  AND ($2::bool = FALSE OR s.parent_project_id IS NULL)
  AND ($3::timestamptz IS NULL OR (s.updated_at, s.id) < ($3::timestamptz, $4::uuid))
ORDER BY s.updated_at DESC, s.id DESC
LIMIT $5;

-- source: attachProjectParentSQL
-- name: AttachProjectParent :one
SELECT s.parent_project_id, s.youtube_video_id, p.title
FROM stitch_projects s
LEFT JOIN stitch_projects p ON p.id = s.parent_project_id
WHERE s.id = $1;
