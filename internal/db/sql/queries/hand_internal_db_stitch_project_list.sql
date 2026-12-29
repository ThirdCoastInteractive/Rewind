-- Queries moved out of internal/db/stitch_project_list.go.
-- The SQL text matches the previous Go statement.

-- source: listOwnedStitchProjectsSQL
-- name: ListOwnedStitchProjectsQuery :many
SELECT p.id, p.title, p.folder_id, p.revision,
       CASE WHEN jsonb_typeof(p.document) = 'object' THEN p.document->>'width' ELSE NULL END,
       CASE WHEN jsonb_typeof(p.document) = 'object' THEN p.document->>'height' ELSE NULL END,
       CASE
         WHEN jsonb_typeof(p.document->'segments') = 'array' THEN p.document->'segments'
         WHEN jsonb_typeof(p.segments) = 'array' THEN p.segments
         ELSE '[]'::jsonb
       END,
       (p.archived_at IS NOT NULL),
       p.updated_at, p.created_by_agent
FROM stitch_projects p
WHERE p.created_by = $1
  AND (
    $2::text = 'all'
    OR ($2::text = 'unfiled' AND p.folder_id IS NULL)
    OR ($2::text = 'folder' AND p.folder_id = $3)
  )
  AND ($4 = '' OR p.title ILIKE $4 ESCAPE E'\\')
  AND (
    $5::text = 'all'
    OR ($5::text = 'archived' AND p.archived_at IS NOT NULL)
    OR ($5::text = 'active' AND p.archived_at IS NULL)
  )
ORDER BY p.updated_at DESC, p.id;
