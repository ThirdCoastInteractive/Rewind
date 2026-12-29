-- name: ListAutomaticPublishCandidates :many
SELECT j.id AS export_id, p.id AS project_id, j.created_by AS owner_id, j.title, j.file_path,
       c.id AS calendar_id, c.version AS calendar_version, c.publish_at, c.kind,
       CASE WHEN c.auto_publish_export_id = j.id AND c.auto_publish_version = c.version
            THEN c.auto_publish_attempts ELSE 0 END::integer AS attempts
FROM stitch_projects p
JOIN calendar_items c ON c.project_id = p.id AND c.status <> 'failed' AND c.publish_at IS NOT NULL
JOIN LATERAL (
    SELECT j.id, j.created_by, j.title, j.file_path
    FROM stitch_jobs j
    WHERE j.project_id = p.id AND j.project_revision = p.revision
      AND j.status = 'ready' AND j.superseded_at IS NULL AND j.file_deleted_at IS NULL AND j.file_path <> ''
      AND COALESCE(j.render_kind, 'export') = 'export'
    ORDER BY j.created_at DESC, j.id DESC LIMIT 1
) j ON true
WHERE p.archived_at IS NULL
  AND p.review_status = 'upload'
  AND p.revision = p.upload_ready_revision
  AND COALESCE(p.youtube_video_id, '') = ''
  AND COALESCE(c.youtube_video_id, '') = ''
  AND p.thumbnail_ready_id = p.thumbnail_id
  AND EXISTS (
      SELECT 1 FROM stitch_thumbnails t
      WHERE t.id = p.thumbnail_id AND t.status = 'rendered' AND t.rev = p.thumbnail_ready_rev
  )
  AND (
      c.auto_publish_export_id IS DISTINCT FROM j.id
      OR c.auto_publish_version IS DISTINCT FROM c.version
      OR c.auto_publish_retry_at <= now()
  )
  AND NOT EXISTS (
      SELECT 1 FROM youtube_uploads yu
      WHERE yu.project_id = p.id AND yu.status IN ('uploaded', 'uploading', 'unknown')
  )
ORDER BY c.publish_at, c.id;

-- name: RecordAutomaticPublishFailure :execrows
UPDATE calendar_items c
SET auto_publish_export_id = sqlc.arg(export_id)::uuid,
    auto_publish_version = c.version,
    auto_publish_attempts = sqlc.arg(attempts)::integer,
    auto_publish_retry_at = sqlc.narg(retry_at)::timestamptz,
    auto_publish_error = left(sqlc.arg(message)::text, 600)
WHERE c.id = sqlc.arg(calendar_id)::uuid
  AND c.version = sqlc.arg(calendar_version)::integer
  AND c.publish_at = sqlc.arg(publish_at)::timestamptz
  AND COALESCE(c.youtube_video_id, '') = ''
  AND c.status <> 'failed'
  AND (c.auto_publish_export_id IS DISTINCT FROM sqlc.arg(export_id)::uuid
      OR c.auto_publish_version IS DISTINCT FROM c.version
      OR c.auto_publish_attempts < sqlc.arg(attempts)::integer);
