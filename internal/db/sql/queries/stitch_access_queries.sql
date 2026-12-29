-- name: StitchProjectCreatedBy :one
SELECT created_by FROM stitch_projects WHERE id = sqlc.arg(id);

-- name: HasStitchEditorGrant :one
SELECT EXISTS (
    SELECT 1
    FROM stitch_project_grants
    WHERE project_id = sqlc.arg(project_id)
      AND user_id = sqlc.arg(user_id)
      AND role = 'editor'
);

-- name: InsertStitchEditorGrant :exec
INSERT INTO stitch_project_grants (project_id, user_id, role)
VALUES (sqlc.arg(project_id), sqlc.arg(user_id), 'editor')
ON CONFLICT (project_id, user_id) DO NOTHING;

-- name: DeleteStitchEditorGrant :exec
DELETE FROM stitch_project_grants
WHERE project_id = sqlc.arg(project_id)
  AND user_id = sqlc.arg(user_id)
  AND role = 'editor';

-- name: ListStitchProjectEditors :many
SELECT u.user_name
FROM stitch_project_grants g
JOIN users u ON u.id = g.user_id
WHERE g.project_id = sqlc.arg(project_id)
  AND g.role = 'editor'
  AND u.deleted_at IS NULL
ORDER BY u.user_name;

-- name: StitchJobProjectID :one
SELECT project_id FROM stitch_jobs WHERE id = sqlc.arg(id);

-- name: UpsertStitchProjectPlacement :exec
INSERT INTO stitch_project_placements (user_id, project_id, folder_id)
VALUES (sqlc.arg(user_id), sqlc.arg(project_id), sqlc.narg(folder_id))
ON CONFLICT (user_id, project_id) DO UPDATE
SET folder_id = EXCLUDED.folder_id,
    updated_at = now();

-- name: ListStitchEditorProjects :many
-- Editor grants for the viewer, filed by that viewer's placement rather than the owner's folder.
-- folder_mode: all, unfiled (placement missing or folder null), folder (placement in a folder they own).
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
WHERE g.user_id = sqlc.arg(user_id)
  AND g.role = 'editor'
  AND p.created_by <> sqlc.arg(user_id)
  AND (
    sqlc.arg(folder_mode)::text = 'all'
    OR (sqlc.arg(folder_mode)::text = 'unfiled' AND (pl.user_id IS NULL OR pl.folder_id IS NULL))
    OR (
      sqlc.arg(folder_mode)::text = 'folder'
      AND pl.folder_id = sqlc.narg(folder_id)
      AND f.created_by = sqlc.arg(user_id)
    )
  )
  AND (
    sqlc.narg(query)::text IS NULL
    OR sqlc.narg(query) = ''
    OR p.title ILIKE '%' || sqlc.narg(query) || '%'
    OR p.description ILIKE '%' || sqlc.narg(query) || '%'
  )
ORDER BY p.updated_at DESC, p.id
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);
