-- name: LockEditorialReview :one
SELECT revision FROM stitch_projects WHERE id=sqlc.arg(id) FOR UPDATE;

-- name: CategorizeGalleryFeedback :exec
UPDATE editorial_feedback f SET categories = sqlc.arg(categories)::text[]
FROM stitch_projects p
WHERE p.id = sqlc.arg(project_id) AND f.project_id = p.id
  AND f.note_version = p.review_note_version AND f.state = 'pending';

-- name: EditorialReviewCover :one
SELECT t.asset_id, t.spec, t.rev FROM stitch_projects p
JOIN stitch_thumbnails t ON t.project_id=p.id AND p.thumbnail_id=t.id
JOIN stitch_assets a ON a.id=t.asset_id AND a.project_id=p.id
WHERE p.id=sqlc.arg(id) AND t.status='rendered';

-- name: EditorialEditOps :one
SELECT operations FROM stitch_edits WHERE id=sqlc.arg(id) AND project_id=sqlc.arg(project_id);

-- name: WriteExtendedChapters :exec
UPDATE stitch_projects SET youtube_chapters=sqlc.arg(chapters) WHERE id=sqlc.arg(id);

-- name: EditorialNestedSource :one
SELECT status, file_deleted_at IS NOT NULL AS removed FROM stitch_jobs WHERE id=sqlc.arg(id);

-- name: SyncEditorialReviewNote :exec
INSERT INTO editorial_feedback AS f (project_id,project_revision,note_version,author_id,scope,note,marks,state,response,response_revision)
 SELECT p.id,p.revision,p.review_note_version,sqlc.narg(actor_id)::uuid,'project',p.review_note,p.review_marks,
 CASE WHEN p.review_status='dropped' THEN 'dropped'
      WHEN p.review_status='upload' THEN 'resolved'
      WHEN p.review_response_revision IS NOT NULL THEN 'responded'
      ELSE 'pending' END,p.review_response,p.review_response_revision
 FROM stitch_projects p WHERE p.id=sqlc.arg(id) AND p.review_note<>''
 ON CONFLICT(project_id,note_version) DO UPDATE
 SET state=excluded.state,response=excluded.response,response_revision=excluded.response_revision;

-- name: EditorialAsset :one
SELECT path,hash,size FROM stitch_assets WHERE project_id=sqlc.arg(project_id) AND id=sqlc.arg(id);
