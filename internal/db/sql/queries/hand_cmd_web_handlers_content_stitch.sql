-- Queries moved out of cmd/web/handlers/content/stitch.go.
-- The SQL text matches the previous Go statement.

-- source: stitchLibraryOwnedSQL
-- name: StitchLibraryOwned :many
SELECT p.id, p.title, p.format, p.quality,
       (CASE WHEN jsonb_typeof(p.document->'segments') = 'array' THEN p.document->'segments' ELSE p.segments END)::jsonb AS segments,
       p.created_at, p.updated_at, p.created_by, p.folder_id, u.user_name AS created_by_name,
       COALESCE(f.name, '') AS folder_name, p.description, p.tags
FROM stitch_projects p
JOIN users u ON u.id = p.created_by
LEFT JOIN stitch_folders f ON f.id = p.folder_id
WHERE ($1::uuid IS NULL OR p.created_by = $1)
  AND ($2::text = 'all' OR ($2 = 'unfiled' AND p.folder_id IS NULL) OR ($2 = 'folder' AND p.folder_id = $3))
  AND ($4::text IS NULL OR $4 = '' OR p.title ILIKE '%' || $4 || '%' OR p.description ILIKE '%' || $4 || '%')
  AND ($5::bool OR p.archived_at IS NULL)
  AND ($6::timestamptz IS NULL OR p.updated_at < $6 OR (p.updated_at = $6 AND p.id > $7))
ORDER BY p.updated_at DESC, p.id
LIMIT $8;

-- source: stitchLibrarySharedSQL
-- name: StitchLibraryShared :many
SELECT p.id, p.title, p.format, p.quality,
       (CASE WHEN jsonb_typeof(p.document->'segments') = 'array' THEN p.document->'segments' ELSE p.segments END)::jsonb AS segments,
       p.created_at, p.updated_at, p.created_by, pl.folder_id, u.user_name AS created_by_name,
       COALESCE(f.name, '')::text AS folder_name, p.description, p.tags
FROM stitch_project_grants g
JOIN stitch_projects p ON p.id = g.project_id
JOIN users u ON u.id = p.created_by
LEFT JOIN stitch_project_placements pl ON pl.user_id = g.user_id AND pl.project_id = g.project_id
LEFT JOIN stitch_folders f ON f.id = pl.folder_id AND f.created_by = g.user_id
WHERE g.user_id = $1 AND g.role = 'editor' AND p.created_by <> $1
  AND ($2::text = 'all' OR ($2 = 'unfiled' AND (pl.user_id IS NULL OR pl.folder_id IS NULL)) OR ($2 = 'folder' AND pl.folder_id = $3 AND f.created_by = $1))
  AND ($4::text IS NULL OR $4 = '' OR p.title ILIKE '%' || $4 || '%' OR p.description ILIKE '%' || $4 || '%')
  AND ($5::bool OR p.archived_at IS NULL)
  AND ($6::timestamptz IS NULL OR p.updated_at < $6 OR (p.updated_at = $6 AND p.id > $7))
ORDER BY p.updated_at DESC, p.id
LIMIT $8;

-- source: stitchLibraryOwnedCountSQL
-- name: StitchLibraryOwnedCount :one
SELECT COUNT(*)
FROM stitch_projects p
WHERE ($1::uuid IS NULL OR p.created_by = $1)
  AND ($2::text = 'all' OR ($2 = 'unfiled' AND p.folder_id IS NULL) OR ($2 = 'folder' AND p.folder_id = $3))
  AND ($4::text IS NULL OR $4 = '' OR p.title ILIKE '%' || $4 || '%' OR p.description ILIKE '%' || $4 || '%')
  AND ($5::bool OR p.archived_at IS NULL);

-- source: stitchLibrarySharedCountSQL
-- name: StitchLibrarySharedCount :one
SELECT COUNT(*)
FROM stitch_project_grants g
JOIN stitch_projects p ON p.id = g.project_id
LEFT JOIN stitch_project_placements pl ON pl.user_id = g.user_id AND pl.project_id = g.project_id
LEFT JOIN stitch_folders f ON f.id = pl.folder_id AND f.created_by = g.user_id
WHERE g.user_id = $1 AND g.role = 'editor' AND p.created_by <> $1
  AND ($2::text = 'all' OR ($2 = 'unfiled' AND (pl.user_id IS NULL OR pl.folder_id IS NULL)) OR ($2 = 'folder' AND pl.folder_id = $3 AND f.created_by = $1))
  AND ($4::text IS NULL OR $4 = '' OR p.title ILIKE '%' || $4 || '%' OR p.description ILIKE '%' || $4 || '%')
  AND ($5::bool OR p.archived_at IS NULL);

-- source: inline:HandleStitchEditor
-- name: StitchHandleStitchEditor :many
SELECT id::text,name,coalesce(show_creator_id::text,'') FROM caption_presets WHERE created_by=$1 ORDER BY show_creator_id NULLS FIRST,lower(name);
