-- Queries moved out of internal/db/stitch_library_archive.go.
-- The SQL text matches the previous Go statement.

-- source: listStitchEditorProjectsForLibrary
-- name: ListStitchEditorProjectsForLibraryQuery :many
SELECT p.id, p.title, p.format, p.quality,
       (CASE WHEN jsonb_typeof(p.document->'segments') = 'array'
             THEN p.document->'segments' ELSE p.segments END)::jsonb AS segments,
       p.created_at, p.updated_at,
       p.created_by, pl.folder_id, u.user_name AS created_by_name,
       COALESCE(f.name, '')::text AS folder_name, p.description, p.tags
FROM stitch_project_grants g
JOIN stitch_projects p ON p.id = g.project_id
JOIN users u ON u.id = p.created_by
LEFT JOIN stitch_project_placements pl ON pl.user_id = g.user_id AND pl.project_id = g.project_id
LEFT JOIN stitch_folders f ON f.id = pl.folder_id AND f.created_by = g.user_id
WHERE g.user_id = $1
  AND g.role = 'editor'
  AND p.created_by <> $1
  AND (
    $2::text = 'all'
    OR ($2::text = 'unfiled' AND (pl.user_id IS NULL OR pl.folder_id IS NULL))
    OR (
      $2::text = 'folder'
      AND pl.folder_id = $3
      AND f.created_by = $1
    )
  )
  AND (
    $4::text IS NULL
    OR $4 = ''
    OR p.title ILIKE '%' || $4 || '%'
    OR p.description ILIKE '%' || $4 || '%'
  )
  AND ($7::bool OR p.archived_at IS NULL)
ORDER BY p.updated_at DESC, p.id
LIMIT $6 OFFSET $5;

-- source: stitchArchivedProjectIDsSQL
-- name: StitchArchivedProjectIDsQuery :many
SELECT id
FROM stitch_projects
WHERE id = ANY($1::uuid[])
  AND archived_at IS NOT NULL;
