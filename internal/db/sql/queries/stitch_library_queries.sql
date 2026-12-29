-- name: ArchiveStitchProject :exec
UPDATE stitch_projects
SET archived_at = now()
WHERE id = sqlc.arg(id)
  AND created_by = sqlc.arg(created_by)
  AND archived_at IS NULL;

-- name: ArchiveStitchProjectForAgent :one
-- The same eligibility applies to preview and execution. Lock the project
-- before archiving so an agent cannot race a submission to human review.
WITH eligible AS (
    SELECT candidate.id FROM stitch_projects AS candidate
    WHERE candidate.id = sqlc.arg(id)
      AND candidate.created_by = sqlc.arg(created_by)
      AND candidate.archived_at IS NULL
      AND candidate.review_status NOT IN ('review', 'upload')
    FOR UPDATE
), archived AS (
    UPDATE stitch_projects AS p
    SET archived_at = now()
    FROM eligible
    WHERE p.id = eligible.id AND NOT sqlc.arg(dry_run)::boolean
    RETURNING p.id
)
SELECT CASE WHEN sqlc.arg(dry_run)::boolean THEN EXISTS (SELECT 1 FROM eligible)
            ELSE EXISTS (SELECT 1 FROM archived) END::boolean;

-- name: ArchiveStitchProjectsForVideo :execrows
-- Archive every live project that cites this video. The archive trigger drops
-- storage_project_video_refs in the same transaction.
UPDATE stitch_projects AS p
SET archived_at = now()
WHERE p.archived_at IS NULL
  AND EXISTS (
    SELECT 1
    FROM storage_project_video_refs r
    WHERE r.project_id = p.id
      AND r.video_id = sqlc.arg(video_id)
  );

-- name: UnarchiveStitchProject :exec
UPDATE stitch_projects
SET archived_at = NULL
WHERE id = sqlc.arg(id)
  AND created_by = sqlc.arg(created_by);
