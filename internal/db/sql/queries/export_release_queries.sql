-- name: ListExportQueueFolders :many
SELECT id::text AS id, name FROM stitch_folders WHERE created_by = sqlc.arg(user_id)::text::uuid ORDER BY name;

-- name: GetProjectPublishAt :one
SELECT publish_at FROM calendar_items
WHERE project_id = $1 AND status <> 'failed' AND publish_at IS NOT NULL
ORDER BY publish_at LIMIT 1;

-- name: GetExportQueueConcurrency :one
SELECT concurrency FROM export_queue_control WHERE id = true;

-- name: LockExportRetryJob :one
SELECT status::text AS status, pid, locked_at,
       (COALESCE(render_kind, 'export') = 'export' AND cancel_requested_at IS NULL
        AND superseded_at IS NULL AND depends_on IS NULL AND COALESCE(hold_reason, '') = '')::boolean AS queued_export
FROM stitch_jobs WHERE id = sqlc.arg(job_id)::text::uuid FOR UPDATE;

-- name: ExportJobNeedsAttention :one
SELECT EXISTS (
    SELECT 1 FROM stitch_export_attempts a
    JOIN stitch_jobs j ON j.project_id = a.project_id
      AND a.project_revision = COALESCE(j.project_revision, 0)
    WHERE j.id = sqlc.arg(job_id)::text::uuid AND a.status = 'needs_attention'
);

-- name: ReopenExportAttempt :exec
UPDATE stitch_export_attempts a
SET status = 'open', attempts = 0, person_reason = sqlc.arg(reason), updated_at = now()
FROM stitch_jobs j
WHERE j.id = sqlc.arg(job_id)::text::uuid
  AND a.project_id = j.project_id
  AND a.project_revision = COALESCE(j.project_revision, 0)
  AND a.status = 'needs_attention';

-- name: ResetExportAttentionJob :exec
UPDATE stitch_jobs
SET attempts = 0,
    last_error = CASE WHEN COALESCE(last_error, '') LIKE 'needs_attention:%' THEN NULL ELSE last_error END
WHERE id = sqlc.arg(job_id)::text::uuid;

-- name: GetStitchSameWork :one
SELECT w.project_id::uuid AS project_id, w.youtube_video_id::text AS youtube_video_id,
       w.state::text AS state, w.overlap_us::bigint AS overlap_us,
       w.project_us::bigint AS project_us, w.other_us::bigint AS other_us,
       w.range_start_us::bigint AS range_start_us, w.range_end_us::bigint AS range_end_us
FROM stitch_same_work(sqlc.arg(target)::uuid) AS w(project_id, youtube_video_id, state, overlap_us, project_us, other_us, range_start_us, range_end_us);

-- name: RecordStitchOverlapOverride :exec
UPDATE stitch_projects
SET overlap_override_at = COALESCE(overlap_override_at, now()),
    overlap_override_by = sqlc.arg(actor_id)
WHERE id = sqlc.arg(project_id);

-- name: SetThumbnailBotActor :exec
SELECT set_config('rewind.actor', 'bot', true);

-- name: GetCoverSweepProjectRevision :one
SELECT revision FROM stitch_projects WHERE id = $1;

-- name: HasCoverSweep :one
SELECT EXISTS (
    SELECT 1 FROM stitch_cover_sweeps
    WHERE project_id = sqlc.arg(project_id) AND project_revision = sqlc.arg(project_revision)
      AND cover_revision = sqlc.arg(cover_revision) AND operation = 'render'
      AND input_version = sqlc.arg(input_version)
);

-- name: RecordCoverSweep :exec
INSERT INTO stitch_cover_sweeps (project_id, project_revision, cover_revision, operation, input_version, thumbnail_id)
SELECT p.id, p.revision, sqlc.arg(cover_revision), 'render', sqlc.arg(input_version), sqlc.arg(thumbnail_id)
FROM stitch_projects p WHERE p.id = sqlc.arg(project_id)
ON CONFLICT DO NOTHING;
