-- name: CreateStitchThumbnail :one
INSERT INTO stitch_thumbnails (project_id, name, size_preset, spec, author_kind, author_id, author_name, last_editor_kind)
VALUES (sqlc.arg(project_id), sqlc.arg(name), sqlc.arg(size_preset), sqlc.arg(spec), sqlc.arg(author_kind), sqlc.arg(author_id), sqlc.arg(author_name), sqlc.arg(author_kind))
RETURNING *;

-- name: GetStitchThumbnail :one
SELECT * FROM stitch_thumbnails WHERE id = sqlc.arg(id);

-- name: GetStitchThumbnailForUpdate :one
SELECT * FROM stitch_thumbnails WHERE id = sqlc.arg(id) FOR UPDATE;

-- name: ListStitchThumbnails :many
SELECT * FROM stitch_thumbnails WHERE project_id = sqlc.arg(project_id)
  AND (sqlc.narg(status)::text IS NULL OR status = sqlc.narg(status))
ORDER BY updated_at DESC, id;

-- name: GetStitchThumbnailForEditor :one
SELECT * FROM stitch_thumbnails WHERE project_id = sqlc.arg(project_id)
ORDER BY (id = sqlc.narg(preferred_id)::uuid) DESC NULLS LAST, updated_at DESC, id
LIMIT 1;

-- name: UpdateStitchThumbnail :one
UPDATE stitch_thumbnails SET spec=sqlc.arg(spec), rev=rev+1, status='draft', asset_id=NULL,
  width=NULL, height=NULL, bytes=NULL, error=NULL, last_editor_kind=sqlc.arg(author_kind), updated_at=now()
WHERE id=sqlc.arg(id) AND rev=sqlc.arg(rev)
RETURNING *;

-- name: ThumbnailRenderOwnsAsset :one
SELECT (
    EXISTS (
        SELECT 1 FROM stitch_thumbnail_renders r
        WHERE r.thumbnail_id = sqlc.arg(thumbnail_id) AND r.asset_id = sqlc.arg(asset_id)
    )
    OR EXISTS (
        SELECT 1 FROM stitch_thumbnails t
        WHERE t.id = sqlc.arg(thumbnail_id) AND t.asset_id = sqlc.arg(asset_id)
    )
) AS owns;

-- name: DeleteUnreferencedStitchAsset :one
DELETE FROM stitch_assets AS a
WHERE a.id = sqlc.arg(id)
  AND NOT EXISTS (SELECT 1 FROM stitch_thumbnails t WHERE t.asset_id = a.id)
  AND NOT EXISTS (SELECT 1 FROM stitch_thumbnail_renders r WHERE r.asset_id = a.id)
  AND NOT EXISTS (SELECT 1 FROM stitch_assets o WHERE o.id <> a.id AND o.path = a.path)
RETURNING a.path;

-- name: MarkThumbnailRendered :execrows
UPDATE stitch_thumbnails SET status='rendered',asset_id=sqlc.arg(asset_id),width=sqlc.arg(width),height=sqlc.arg(height),bytes=sqlc.arg(bytes),error=NULL,last_editor_kind=sqlc.arg(author_kind),updated_at=now()
WHERE id=sqlc.arg(id) AND rev=sqlc.arg(rev);

-- name: RecordThumbnailRender :exec
INSERT INTO stitch_thumbnail_renders(thumbnail_id,rev,asset_id,quality,width,height,bytes)
VALUES(sqlc.arg(thumbnail_id),sqlc.arg(rev),sqlc.arg(asset_id),sqlc.arg(quality),sqlc.arg(width),sqlc.arg(height),sqlc.arg(bytes));

-- name: ListThumbnailRenders :many
SELECT r.* FROM stitch_thumbnail_renders r WHERE r.thumbnail_id=sqlc.arg(thumbnail_id) ORDER BY r.created_at DESC;

-- name: GetNewestRenderedThumbnailByPreset :one
SELECT t.* FROM stitch_thumbnail_renders r JOIN stitch_thumbnails t ON t.id=r.thumbnail_id
WHERE t.project_id=sqlc.arg(project_id) AND t.size_preset=sqlc.arg(size_preset)
  AND t.status='rendered' AND t.asset_id=r.asset_id
ORDER BY r.created_at DESC,r.thumbnail_id DESC LIMIT 1;

-- name: GetProjectSelectedThumbnail :one
SELECT thumbnail_id FROM stitch_projects WHERE id=sqlc.arg(project_id);

-- name: MarkThumbnailError :execrows
UPDATE stitch_thumbnails SET status='error',error=sqlc.arg(error),last_editor_kind=sqlc.arg(author_kind),updated_at=now()
WHERE id=sqlc.arg(id) AND rev=sqlc.arg(rev);

-- name: RecordThumbnailProjectSelection :execrows
UPDATE stitch_thumbnails SET rev=rev+1,last_editor_kind=sqlc.arg(author_kind),updated_at=now()
WHERE id=sqlc.arg(id) AND rev=sqlc.arg(rev);

-- name: GetThumbnailLastEditor :one
SELECT author_kind,author_id,author_name FROM thumb_history WHERE thumbnail_id=sqlc.arg(thumbnail_id) ORDER BY rev DESC,id DESC LIMIT 1;

-- name: ListThumbnailStylePeopleAt :many
SELECT DISTINCT p.id::text FROM face_observations f JOIN face_index_sets s ON s.id=f.set_id JOIN people p ON p.id=f.person_id
WHERE s.video_id=sqlc.arg(video_id)::uuid AND s.active AND s.status='succeeded' AND s.model_id=sqlc.arg(model_id) AND s.asset_fingerprint=sqlc.arg(asset_fingerprint)
  AND NOT f.dismissed AND f.eligible AND p.merged_into IS NULL AND abs(f.sample_ts-sqlc.arg(sample_ts))<2
ORDER BY p.id::text LIMIT 2;

-- name: GetThumbnailAuthor :one
SELECT author_kind,author_id,author_name FROM stitch_thumbnails WHERE id=sqlc.arg(id);

-- name: GetProjectThumbnailForUpdate :one
SELECT thumbnail_id FROM stitch_projects WHERE id=sqlc.arg(id) AND created_by=sqlc.arg(owner_id) FOR UPDATE;

-- name: SetProjectThumbnail :execrows
UPDATE stitch_projects SET thumbnail_id=sqlc.narg(thumbnail_id) WHERE id=sqlc.arg(id) AND created_by=sqlc.arg(owner_id);

-- name: AppendThumbnailHistory :exec
INSERT INTO thumb_history (thumbnail_id, rev, author_kind, author_id, author_name, action, summary, spec_before, spec_after, project_thumbnail_before, project_thumbnail_after, undo_of_rev, redo_of_rev)
VALUES (sqlc.arg(thumbnail_id), sqlc.arg(rev), sqlc.arg(author_kind), sqlc.arg(author_id), sqlc.arg(author_name), sqlc.arg(action), sqlc.arg(summary), sqlc.arg(spec_before), sqlc.arg(spec_after), sqlc.narg(project_thumbnail_before), sqlc.narg(project_thumbnail_after), sqlc.narg(undo_of_rev), sqlc.narg(redo_of_rev));

-- name: ListThumbnailHistory :many
SELECT * FROM thumb_history WHERE thumbnail_id=sqlc.arg(thumbnail_id) ORDER BY rev DESC,id DESC LIMIT sqlc.arg(row_limit);

-- name: CreateRetryRequest :one
INSERT INTO retry_requests (kind,target_id,project_id,note,requested_by,target_author_kind,target_author_id)
VALUES (sqlc.arg(kind),sqlc.arg(target_id),sqlc.arg(project_id),sqlc.arg(note),sqlc.arg(requested_by),sqlc.narg(target_author_kind),sqlc.narg(target_author_id))
RETURNING *;

-- name: ListRetryRequests :many
SELECT r.* FROM retry_requests r JOIN stitch_projects p ON p.id=r.project_id
WHERE (sqlc.narg(project_id)::uuid IS NULL OR r.project_id=sqlc.narg(project_id))
  AND (p.created_by=sqlc.arg(user_id) OR EXISTS(SELECT 1 FROM stitch_project_grants g WHERE g.project_id=p.id AND g.user_id=sqlc.arg(user_id) AND g.role='editor') OR EXISTS(SELECT 1 FROM users u WHERE u.id=sqlc.arg(user_id) AND u.role='admin'))
  AND (sqlc.narg(kind)::text IS NULL OR r.kind=sqlc.narg(kind))
  AND (sqlc.narg(status)::text IS NULL OR r.status=sqlc.narg(status))
  AND (sqlc.narg(author_id)::uuid IS NULL OR r.target_author_id=sqlc.narg(author_id))
ORDER BY r.requested_at DESC LIMIT sqlc.arg(row_limit);

-- name: UpsertThumbStyle :exec
INSERT INTO thumb_styles(owner_id,key,inherits,body) VALUES(sqlc.arg(owner_id),sqlc.arg(key),sqlc.narg(inherits),sqlc.arg(body))
ON CONFLICT(owner_id,key) DO UPDATE SET inherits=EXCLUDED.inherits,body=EXCLUDED.body,updated_at=now();

-- name: GetThumbStyle :one
SELECT * FROM thumb_styles WHERE owner_id=sqlc.arg(owner_id) AND key=sqlc.arg(key);

-- name: ListThumbStyles :many
SELECT * FROM thumb_styles WHERE owner_id=sqlc.arg(owner_id) ORDER BY key;

-- name: ResolveRetryRequest :one
UPDATE retry_requests SET status='resolved',resolution=sqlc.arg(resolution),new_target_id=sqlc.narg(new_target_id),resolved_by=sqlc.arg(resolved_by),resolved_at=now(),comment=sqlc.arg(comment)
WHERE id=sqlc.arg(id) AND status='open'
RETURNING *;

-- name: GetRetryRequest :one
SELECT * FROM retry_requests WHERE id=sqlc.arg(id);

-- name: GetTenantVideoByID :one
SELECT * FROM videos WHERE id=sqlc.arg(id) AND COALESCE(tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=sqlc.arg(tenant_id);

-- name: GetProjectThumbnailHistory :many
SELECT h.thumbnail_id,h.rev,h.at,h.author_kind,h.author_name,h.action,h.summary FROM thumb_history h JOIN stitch_thumbnails t ON t.id=h.thumbnail_id
WHERE t.project_id=sqlc.arg(project_id) ORDER BY h.at DESC LIMIT sqlc.arg(row_limit);

-- name: GetOverlayCreationActor :one
SELECT e.actor_kind,e.actor_id,e.actor_name
FROM stitch_edits e
WHERE e.project_id=sqlc.arg(project_id)
  AND e.after_document @> jsonb_build_object('overlays', jsonb_build_array(jsonb_build_object('id',sqlc.arg(overlay_id)::text)))
  AND NOT (e.before_document @> jsonb_build_object('overlays', jsonb_build_array(jsonb_build_object('id',sqlc.arg(overlay_id)::text))))
ORDER BY e.revision ASC LIMIT 1;

-- name: ResolveStitchOverlayTarget :one
SELECT p.id AS project_id,p.created_by AS owner_id
FROM stitch_projects p
WHERE p.document @> jsonb_build_object('overlays',jsonb_build_array(jsonb_build_object('id',sqlc.arg(overlay_id)::text)))
ORDER BY p.id LIMIT 1;
