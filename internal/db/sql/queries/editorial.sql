-- name: EditorialProfile :one
SELECT * FROM editorial_profiles WHERE scope=sqlc.arg(scope) AND target=sqlc.arg(target) ORDER BY revision DESC LIMIT 1;

-- name: EditorialJob :one
SELECT * FROM editorial_jobs WHERE id=sqlc.arg(id) AND owner_id=sqlc.arg(owner_id);

-- name: EditorialReviewProject :one
SELECT p.document,p.title,p.revision,p.parent_project_id,p.archived_at IS NOT NULL AS archived,
 EXISTS(SELECT 1 FROM stitch_thumbnails t WHERE t.project_id=p.id AND t.id=p.thumbnail_id AND t.status='rendered') AS rendered,
 (pp.id IS NOT NULL AND pp.archived_at IS NULL)::boolean AS parent_valid,
 (pp.archived_at IS NOT NULL AND pp.review_status='dropped')::boolean AS parent_dropped
FROM stitch_projects p
LEFT JOIN stitch_projects pp ON pp.id=p.parent_project_id AND pp.created_by=p.created_by AND pp.id<>p.id
WHERE p.id=sqlc.arg(id);

-- name: EditorialSource :one
SELECT duration_seconds,video_path,title,channel_row_id FROM videos WHERE id=sqlc.arg(id);

-- name: EditorialHistory :many
SELECT * FROM editorial_profiles WHERE scope=sqlc.arg(scope) AND target=sqlc.arg(target)
ORDER BY revision DESC LIMIT sqlc.arg(page_size) OFFSET sqlc.arg(page_offset);

-- name: EditorialClip :one
SELECT * FROM clips WHERE source='editorial' AND source_ref=sqlc.arg(source_ref);

-- name: MarkEditorialClip :exec
UPDATE clips SET source='editorial',source_ref=sqlc.arg(source_ref) WHERE id=sqlc.arg(id);

-- name: LinkEditorialRun :execrows
INSERT INTO editorial_runs(job_id,run_id)
SELECT id,sqlc.arg(run_id)::uuid FROM editorial_jobs
WHERE id=sqlc.arg(job_id) AND owner_id=sqlc.arg(owner_id) AND status='active' FOR SHARE;

-- name: IsEditorialRun :one
SELECT EXISTS(SELECT FROM editorial_runs WHERE run_id=sqlc.arg(run_id)) AS assigned;
