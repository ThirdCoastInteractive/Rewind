-- name: ListStudioClips :many
SELECT c.id, c.video_id, c.title, c.duration, c.updated_at, c.created_by, v.title AS video_title
FROM clips c JOIN videos v ON v.id = c.video_id
WHERE (sqlc.narg(owner_id)::uuid IS NULL OR c.created_by = sqlc.narg(owner_id))
  AND (sqlc.narg(tenant_id)::uuid IS NULL OR v.tenant_id = sqlc.narg(tenant_id)::uuid)
  AND v.deleted_at IS NULL
  AND (c.archived_at IS NOT NULL) = sqlc.arg(archived)::boolean
  AND (sqlc.arg(search_text)::text = ''
      OR strpos(lower(c.title), lower(sqlc.arg(search_text)::text)) > 0
      OR strpos(lower(v.title), lower(sqlc.arg(search_text)::text)) > 0)
ORDER BY c.updated_at DESC, c.id
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: ListStudioExports :many
SELECT * FROM (
    SELECT ce.id, 'clip'::text AS kind, c.title, ce.status::text AS status,
           ce.created_at, c.video_id, c.id AS clip_id
    FROM clip_exports ce JOIN clips c ON c.id = ce.clip_id JOIN videos v ON v.id = c.video_id
    WHERE ce.created_by = sqlc.arg(owner_id)
      AND (sqlc.narg(tenant_id)::uuid IS NULL OR v.tenant_id = sqlc.narg(tenant_id)::uuid)
    UNION ALL
    SELECT sj.id, 'stitch'::text, sj.title, sj.status::text, sj.created_at,
           NULL::uuid, NULL::uuid
    FROM stitch_jobs sj WHERE sj.created_by = sqlc.arg(owner_id)
 OR EXISTS (SELECT 1 FROM stitch_project_grants g WHERE g.project_id=sj.project_id AND g.user_id=sqlc.arg(owner_id) AND g.role='editor')
) exports
ORDER BY created_at DESC, id
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);
