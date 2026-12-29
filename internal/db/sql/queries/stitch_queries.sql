-- name: SearchClipsForStitch :many
-- Cross-video clip search for the stitch clip browser.
SELECT c.id, c.video_id, c.start_ts, c.end_ts, c.duration,
       c.title, c.color, c.created_at,
       v.title AS video_title
FROM clips c
JOIN videos v ON c.video_id = v.id
WHERE (sqlc.arg(query)::text = '' OR c.title ILIKE '%' || sqlc.arg(query) || '%' OR v.title ILIKE '%' || sqlc.arg(query) || '%')
ORDER BY
    CASE WHEN sqlc.arg(sort_by)::text = 'alpha'    THEN c.title     END ASC,
    CASE WHEN sqlc.arg(sort_by)::text = 'duration' THEN c.duration  END DESC,
    c.created_at DESC
LIMIT sqlc.arg(lim) OFFSET sqlc.arg(off);

-- name: GetClipsForStitch :many
-- Bulk load clip data for the encoder (timestamps, crops).
SELECT c.id, c.video_id, c.start_ts, c.end_ts, c.duration, c.crops, c.filter_stack, c.shot_list,
       v.video_path, v.tenant_id
FROM clips c
JOIN videos v ON v.id = c.video_id
WHERE c.id = ANY(sqlc.arg(ids)::uuid[]);

-- name: CreateStitchJob :one
INSERT INTO stitch_jobs (created_by, title, format, quality, segments, global_filters, project_id)
VALUES (sqlc.arg(created_by), sqlc.arg(title), sqlc.arg(format), sqlc.arg(quality),
        sqlc.arg(segments), sqlc.arg(global_filters), sqlc.narg(project_id))
RETURNING id;

-- name: GetStitchJob :one
SELECT id, created_by, title, format, quality, segments, global_filters, status, progress_pct,
       file_path, size_bytes, last_error, created_at, updated_at
FROM stitch_jobs
WHERE id = sqlc.arg(id);

-- name: GetStitchJobStatus :one
SELECT id, status, progress_pct, file_path, last_error
FROM stitch_jobs
WHERE id = sqlc.arg(id);

-- name: FindAndLockPendingStitchJob :one
-- Only the verifier may release a dependent export. A terminal ML job by
-- itself says nothing about the disputed source occurrences.
WITH exhausted AS (
    UPDATE stitch_jobs
    SET status='error', last_error=CASE WHEN btrim(COALESCE(last_error,'')) = '' THEN 'attempt cap reached before claim' ELSE last_error || '; attempt cap reached before claim' END,
        locked_at=NULL, locked_by='', updated_at=NOW()
    WHERE id IN (
        SELECT id FROM stitch_jobs
        WHERE status='queued' AND COALESCE(render_kind,'export')='export' AND attempts>=5
          AND COALESCE(hold_reason,'')='' AND depends_on IS NULL
        ORDER BY created_at,id LIMIT 100 FOR UPDATE SKIP LOCKED
    )
    RETURNING id
), queue_lock AS MATERIALIZED (
    SELECT id FROM export_queue_control WHERE id=true AND NOT paused FOR SHARE
)
UPDATE stitch_jobs
SET status     = 'processing',
    censor_result = NULL,
    locked_at  = NOW(),
    locked_by  = sqlc.arg(locked_by),
    started_at = NOW(),
    attempts = attempts + 1,
    hold_reason = '',
    depends_on = NULL,
    stage = CASE WHEN stage = 'held' THEN '' ELSE stage END,
    updated_at = NOW()
WHERE id = (
    SELECT j.id FROM stitch_jobs j CROSS JOIN queue_lock
    WHERE j.status = 'queued'
      AND j.status <> 'cancelled'
      AND j.attempts < 5
      AND j.cancel_requested_at IS NULL AND j.superseded_at IS NULL
      AND COALESCE(j.hold_reason,'')='' AND j.depends_on IS NULL
      AND (j.render_kind IS NULL OR j.render_kind = 'export')
      AND (j.locked_at IS NULL OR j.locked_at < NOW() - INTERVAL '10 minutes')
      AND NOT EXISTS (
          SELECT 1 FROM stitch_export_attempts budget
          WHERE budget.project_id = j.project_id
            AND budget.project_revision = COALESCE(j.project_revision, 0)
            AND budget.status = 'needs_attention'
      )
    ORDER BY j.priority ASC,
             j.queue_pos ASC NULLS LAST,
             CASE WHEN COALESCE(j.render_kind, 'export') = 'export' THEN 0 ELSE 1 END ASC,
             CASE WHEN j.is_short THEN 0 ELSE 1 END ASC,
             j.created_at ASC,
             j.id ASC
    LIMIT 1
    FOR UPDATE OF j SKIP LOCKED
)
RETURNING id, created_by, title, format, quality, segments, global_filters, document_snapshot, project_revision, render_options, render_kind, range_start_us, range_end_us, frame_time_us;

-- name: FindAndLockPendingStitchFrameJob :one
-- Claim the next queued frame, preview, or thumbnail. Export rows stay on the export claim.
-- Cancelled rows are not claimed. Oldest created_at first.
WITH exhausted AS (
    UPDATE stitch_jobs
    SET status='error', last_error=CASE WHEN btrim(COALESCE(last_error,'')) = '' THEN 'attempt cap reached before claim' ELSE last_error || '; attempt cap reached before claim' END,
        locked_at=NULL, locked_by='', updated_at=NOW()
    WHERE id IN (
        SELECT id FROM stitch_jobs
        WHERE status='queued' AND COALESCE(render_kind,'export')<>'export' AND attempts>=5
        ORDER BY created_at,id LIMIT 100 FOR UPDATE SKIP LOCKED
    )
    RETURNING id
)
UPDATE stitch_jobs
SET status     = 'processing',
    censor_result = NULL,
    locked_at  = NOW(),
    locked_by  = sqlc.arg(locked_by),
    started_at = NOW(),
    attempts = attempts + 1,
    updated_at = NOW()
WHERE id = (
    SELECT id FROM stitch_jobs
    WHERE status = 'queued'
      AND status <> 'cancelled'
      AND attempts < 5
      AND COALESCE(render_kind, 'export') <> 'export'
      AND (locked_at IS NULL OR locked_at < NOW() - INTERVAL '10 minutes')
    ORDER BY created_at ASC, id ASC
    LIMIT 1
    FOR UPDATE SKIP LOCKED
)
RETURNING id, created_by, title, format, quality, segments, global_filters, document_snapshot, project_revision, render_options, render_kind, range_start_us, range_end_us, frame_time_us;

-- name: UpdateStitchJobPID :exec
UPDATE stitch_jobs
SET pid = sqlc.arg(pid), updated_at = NOW()
WHERE id = sqlc.arg(id);

-- name: UpdateStitchJobProgress :exec
UPDATE stitch_jobs
SET progress_pct = LEAST(99,GREATEST(progress_pct, sqlc.arg(progress_pct))), stage=COALESCE(sqlc.narg(stage),stage), progress_out_us=COALESCE(sqlc.narg(progress_out_us),progress_out_us), progress_speed=COALESCE(sqlc.narg(progress_speed),progress_speed), last_progress_at=COALESCE(sqlc.narg(last_progress_at),last_progress_at), updated_at=NOW()
WHERE id = sqlc.arg(id) AND status='processing';

-- name: FinishStitchJobReady :exec
UPDATE stitch_jobs
SET status           = 'ready',
    file_path        = sqlc.arg(file_path),
    size_bytes       = sqlc.arg(size_bytes),
    duration_seconds = sqlc.narg(duration_seconds),
    progress_pct     = 100,
    finished_at      = NOW(),
    locked_at        = NULL,
    locked_by        = NULL,
    pid              = NULL,
    last_accessed_at = NOW(),
    updated_at       = NOW()
WHERE id = sqlc.arg(id)
  AND status = 'processing';

-- name: FinishStitchJobError :exec
UPDATE stitch_jobs
SET status      = 'error',
    last_error  = sqlc.arg(last_error),
    finished_at = NOW(),
    locked_at   = NULL,
    locked_by   = NULL,
    pid         = NULL,
    updated_at  = NOW()
WHERE id = sqlc.arg(id)
  AND status = 'processing';

-- name: RequeueAllProcessingStitchJobs :exec
-- Startup recovery: this process died, so every processing row is orphaned.
UPDATE stitch_jobs
SET status     = 'queued',
    locked_at  = NULL,
    locked_by  = NULL,
    progress_pct = 0,
    updated_at = NOW()
WHERE status = 'processing'
  AND status <> 'cancelled';

-- name: ResetStuckStitchJobs :exec
-- Periodic recovery for a processing row whose owner stopped refreshing updated_at.
-- A live worker touches updated_at about every 15s while it still holds locked_by.
-- A preflight has no render to protect. Resume after twelve missed touches,
-- keeping the attempt budget on a crash. Long renders keep the 30 min grace.
UPDATE stitch_jobs
SET status     = 'queued',
    locked_at  = NULL,
    locked_by  = NULL,
    progress_pct = 0,
    updated_at = NOW()
WHERE status = 'processing'
  AND status <> 'cancelled'
  AND cancel_requested_at IS NULL AND superseded_at IS NULL
  AND COALESCE(hold_reason,'') = '' AND depends_on IS NULL
  AND (updated_at < NOW() - INTERVAL '30 minutes'
       OR (stage = 'preparing' AND COALESCE(render_kind,'export') = 'export'
           AND updated_at < NOW() - INTERVAL '3 minutes'));

-- name: UpdateStitchJobLastAccessed :exec
UPDATE stitch_jobs
SET last_accessed_at = NOW(), updated_at = NOW()
WHERE id = sqlc.arg(id);

-- ============================================================================
-- Stitch projects (persistent editor state)
-- ============================================================================

-- name: ListStitchProjects :many
-- List stitch projects. user_id NULL = every owner. folder_mode:
--   all     ignore folder
--   unfiled folder_id IS NULL
--   folder  folder_id = folder_id arg
SELECT p.id, p.title, p.format, p.quality,
       (CASE WHEN jsonb_typeof(p.document->'segments') = 'array'
             THEN p.document->'segments' ELSE p.segments END)::jsonb AS segments,
       p.created_at, p.updated_at,
       p.created_by, p.folder_id, u.user_name AS created_by_name,
       COALESCE(f.name, '') AS folder_name, p.description, p.tags
FROM stitch_projects p
JOIN users u ON u.id = p.created_by
LEFT JOIN stitch_folders f ON f.id = p.folder_id
WHERE (sqlc.narg(user_id)::uuid IS NULL OR p.created_by = sqlc.narg(user_id))
  AND (
    sqlc.arg(folder_mode)::text = 'all'
    OR (sqlc.arg(folder_mode)::text = 'unfiled' AND p.folder_id IS NULL)
    OR (sqlc.arg(folder_mode)::text = 'folder' AND p.folder_id = sqlc.narg(folder_id))
  )
  AND (sqlc.narg(query)::text IS NULL OR sqlc.narg(query) = '' OR p.title ILIKE '%' || sqlc.narg(query) || '%' OR p.description ILIKE '%' || sqlc.narg(query) || '%')
  AND (sqlc.arg(include_archived)::bool OR p.archived_at IS NULL)
ORDER BY p.updated_at DESC, p.id
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: ListStitchProjectOwners :many
SELECT u.id, u.user_name, COUNT(*)::bigint AS project_count
FROM stitch_projects p
JOIN users u ON u.id = p.created_by
WHERE u.deleted_at IS NULL
GROUP BY u.id, u.user_name
ORDER BY u.user_name;

-- name: ListStitchFoldersForUser :many
SELECT f.id, f.created_by, f.parent_id, f.name, f.created_at, f.updated_at,
       (SELECT COUNT(*)::bigint FROM stitch_projects p WHERE p.folder_id = f.id) AS project_count
FROM stitch_folders f
WHERE f.created_by = sqlc.arg(user_id)
ORDER BY f.name;

-- name: GetStitchFolder :one
SELECT id, created_by, parent_id, name, created_at, updated_at
FROM stitch_folders
WHERE id = sqlc.arg(id);

-- name: ListStitchLibraryFolders :many
WITH folders AS (
    SELECT id, created_by, parent_id, name, created_at, updated_at
    FROM stitch_folders
    WHERE created_by = ANY(sqlc.arg(owner_ids)::uuid[])
), placements AS (
    SELECT f.id AS folder_id
    FROM folders f
    JOIN stitch_projects p ON p.folder_id = f.id AND p.created_by = f.created_by
    WHERE sqlc.arg(include_archived)::bool OR p.archived_at IS NULL
    UNION ALL
    SELECT f.id AS folder_id
    FROM folders f
    JOIN stitch_project_placements pl ON pl.folder_id = f.id AND pl.user_id = f.created_by
    JOIN stitch_project_grants g ON g.project_id = pl.project_id AND g.user_id = pl.user_id AND g.role = 'editor'
    JOIN stitch_projects p ON p.id = pl.project_id AND p.created_by <> pl.user_id
    WHERE pl.user_id = sqlc.arg(viewer_id)::uuid
      AND (sqlc.arg(include_archived)::bool OR p.archived_at IS NULL)
), counts AS (
    SELECT folder_id, count(*) AS n FROM placements GROUP BY folder_id
)
SELECT f.id, f.created_by, f.parent_id, f.name, f.created_at, f.updated_at,
       COALESCE(c.n, 0)::bigint AS project_count
FROM folders f
LEFT JOIN counts c ON c.folder_id = f.id
ORDER BY f.name, f.id;

-- name: CreateStitchFolder :one
-- Same owner, parent, and name returns the existing folder. A second insert
-- would hit the partial unique indexes and show up as a Postgres error.
WITH ins AS (
    INSERT INTO stitch_folders (created_by, parent_id, name)
    SELECT sqlc.arg(created_by), sqlc.narg(parent_id), sqlc.arg(name)
    WHERE NOT EXISTS (
        SELECT 1 FROM stitch_folders
        WHERE created_by = sqlc.arg(created_by)
          AND lower(name) = lower(sqlc.arg(name))
          AND parent_id IS NOT DISTINCT FROM sqlc.narg(parent_id)
    )
    RETURNING id, created_by, parent_id, name, created_at, updated_at
)
SELECT id, created_by, parent_id, name, created_at, updated_at FROM ins
UNION ALL
SELECT id, created_by, parent_id, name, created_at, updated_at FROM stitch_folders
WHERE created_by = sqlc.arg(created_by)
  AND lower(name) = lower(sqlc.arg(name))
  AND parent_id IS NOT DISTINCT FROM sqlc.narg(parent_id)
  AND NOT EXISTS (SELECT 1 FROM ins)
LIMIT 1;

-- name: RenameStitchFolder :exec
UPDATE stitch_folders
SET name = sqlc.arg(name), updated_at = now()
WHERE id = sqlc.arg(id) AND created_by = sqlc.arg(created_by);

-- name: DeleteStitchFolder :exec
DELETE FROM stitch_folders
WHERE id = sqlc.arg(id) AND created_by = sqlc.arg(created_by);

-- name: MoveStitchProject :exec
UPDATE stitch_projects
SET folder_id = sqlc.narg(folder_id), updated_at = now()
WHERE id = sqlc.arg(id) AND created_by = sqlc.arg(created_by);

-- name: GetStitchProject :one
SELECT id, created_by, title, format, quality, segments, global_filters, created_at, updated_at, description, tags, created_by_agent
FROM stitch_projects
WHERE id = sqlc.arg(id);

-- name: UpdateStitchProjectYouTube :exec
UPDATE stitch_projects
SET description = sqlc.arg(description),
    tags = sqlc.arg(tags),
    updated_at = NOW()
WHERE id = sqlc.arg(id)
  AND created_by = sqlc.arg(created_by);

-- name: GetStitchYouTubePackaging :one
SELECT title, description, tags, youtube_chapters, youtube_playlist
FROM stitch_projects
WHERE id = sqlc.arg(id);

-- name: GetStitchPublishParent :one
SELECT COALESCE(parent.youtube_video_id, '')::text AS parent_youtube_id,
       (
           COALESCE(child.document->>'height', '') ~ '^[0-9]+$'
           AND COALESCE(child.document->>'width', '') ~ '^[0-9]+$'
           AND (child.document->>'height')::int > (child.document->>'width')::int
           AND (child.document->>'width')::int > 0
       )::boolean AS portrait
FROM stitch_projects child
LEFT JOIN stitch_projects parent ON parent.id = child.parent_project_id
WHERE child.id = sqlc.arg(id);

-- name: CreateStitchProject :one
-- New projects are always canonical documents (editor_enabled is set, never a product switch).
INSERT INTO stitch_projects (created_by, title, document, document_version, editor_enabled, revision)
VALUES (sqlc.arg(created_by), sqlc.arg(title), sqlc.arg(document), 1, true, 0)
RETURNING id;

-- name: CreateStitchProjectWithID :execrows
-- Deterministic ID makes client retries safe. An existing row is left unchanged.
INSERT INTO stitch_projects (id, created_by, title, created_by_agent)
VALUES (sqlc.arg(id), sqlc.arg(created_by), sqlc.arg(title), COALESCE(NULLIF(sqlc.arg(created_by_agent)::text,''),'manual'))
ON CONFLICT (id) DO NOTHING;

-- name: UpdateStitchProject :exec
UPDATE stitch_projects
SET title          = sqlc.arg(title),
    format         = sqlc.arg(format),
    quality        = sqlc.arg(quality),
    segments       = sqlc.arg(segments),
    global_filters = sqlc.arg(global_filters),
    updated_at     = NOW()
WHERE id = sqlc.arg(id)
  AND created_by = sqlc.arg(user_id);

-- name: DeleteStitchProject :exec
DELETE FROM stitch_projects
WHERE id = sqlc.arg(id)
  AND created_by = sqlc.arg(user_id);

-- name: SetStitchForkedFrom :exec
-- forked_from links a copied project to the project it was forked from.
UPDATE stitch_projects
SET forked_from = sqlc.arg(forked_from)
WHERE id = sqlc.arg(id);

-- name: ListStitchJobsByProject :many
-- List all stitch jobs for a project, newest first. Used to show export history.
SELECT id, title, status, progress_pct, file_path, size_bytes, last_error, created_at, finished_at
FROM stitch_jobs
WHERE project_id = sqlc.arg(project_id)
ORDER BY created_at DESC
LIMIT 20;

-- name: LatestStitchJobPerProject :many
-- Get the latest stitch job for each project (for library cards).
SELECT DISTINCT ON (project_id)
    project_id, id, status, progress_pct, file_path, created_at
FROM stitch_jobs
WHERE project_id = ANY(sqlc.arg(project_ids)::uuid[])
ORDER BY project_id, created_at DESC;

-- ============================================================================
-- Universal source browser (unified search across clips, videos, exports)
-- ============================================================================

-- name: SearchSourcesForStitch :many
-- Combined search across clips, videos, and completed exports.
-- Returns a unified result set with a source_type discriminator.
SELECT * FROM (
    -- Clips
    SELECT 'clip'::text AS source_type,
           c.id AS source_id,
           c.video_id,
           c.title,
           v.title AS parent_title,
           c.duration,
           c.start_ts,
           c.end_ts,
           c.color,
           c.created_at,
           ''::text AS file_path
    FROM clips c
    JOIN videos v ON c.video_id = v.id
    WHERE (c.created_by = sqlc.arg(owner_id)::uuid) AND (sqlc.arg(source_filter)::text = '' OR sqlc.arg(source_filter)::text = 'all' OR sqlc.arg(source_filter)::text = 'clip')
      AND (sqlc.arg(query)::text = '' OR c.title ILIKE '%' || sqlc.arg(query) || '%' OR v.title ILIKE '%' || sqlc.arg(query) || '%')

    UNION ALL

    -- Videos
    SELECT 'video'::text AS source_type,
           v.id AS source_id,
           v.id AS video_id,
           v.title,
           v.uploader AS parent_title,
           COALESCE(CASE WHEN v.ingest_open THEN v.playable_through ELSE v.duration_seconds END, 0)::float8 AS duration,
           0::float8 AS start_ts,
           COALESCE(CASE WHEN v.ingest_open THEN v.playable_through ELSE v.duration_seconds END, 0)::float8 AS end_ts,
           ''::text AS color,
           v.created_at,
           ''::text AS file_path
    FROM videos v
    WHERE (sqlc.arg(source_filter)::text = '' OR sqlc.arg(source_filter)::text = 'all' OR sqlc.arg(source_filter)::text = 'video')
      AND (sqlc.arg(query)::text = '' OR v.search @@ websearch_to_tsquery('simple', sqlc.arg(query))
           OR strpos(lower(v.title), lower(sqlc.arg(query))) > 0
           OR strpos(lower(v.uploader), lower(sqlc.arg(query))) > 0)

    UNION ALL

    -- Topic-bound context windows (playable ranges)
    SELECT 'context'::text AS source_type,
           cw.id AS source_id,
           cw.video_id,
           cw.title,
           t.title AS parent_title,
           (cw.end_ts - cw.start_ts)::float8 AS duration,
           cw.start_ts,
           cw.end_ts,
           ''::text AS color,
           cw.updated_at AS created_at,
           ''::text AS file_path
    FROM context_window_topics cwt
    JOIN context_windows cw ON cw.id = cwt.window_id
    JOIN topics t ON t.slug = cwt.topic_slug
    JOIN videos v ON v.id = cw.video_id
    WHERE NOT cw.stale AND cw.kind = 'window'
      AND (sqlc.arg(source_filter)::text = '' OR sqlc.arg(source_filter)::text = 'all' OR sqlc.arg(source_filter)::text = 'context')
      AND sqlc.arg(query)::text <> ''
      AND (t.slug = sqlc.arg(query)
           OR t.title ILIKE '%' || sqlc.arg(query) || '%'
           OR cw.title ILIKE '%' || sqlc.arg(query) || '%'
           OR v.title ILIKE '%' || sqlc.arg(query) || '%')

    UNION ALL

    -- Stitch exports (ready only)
    SELECT 'stitch'::text AS source_type,
           sj.id AS source_id,
           NULL::uuid AS video_id,
           sj.title,
           sj.format AS parent_title,
           COALESCE(sj.duration_seconds, 0)::float8 AS duration,
           0::float8 AS start_ts,
           COALESCE(sj.duration_seconds, 0)::float8 AS end_ts,
           ''::text AS color,
           sj.created_at,
           sj.file_path
    FROM stitch_jobs sj
    WHERE sj.created_by = sqlc.arg(owner_id)::uuid AND sj.status = 'ready' AND sj.file_path != '' AND sj.superseded_at IS NULL
      AND (sqlc.arg(source_filter)::text = '' OR sqlc.arg(source_filter)::text = 'all' OR sqlc.arg(source_filter)::text = 'stitch')
      AND (sqlc.arg(query)::text = '' OR sj.title ILIKE '%' || sqlc.arg(query) || '%')
) AS combined
ORDER BY
    CASE WHEN sqlc.arg(sort_by)::text = 'alpha'    THEN combined.title    END ASC,
    CASE WHEN sqlc.arg(sort_by)::text = 'duration' THEN combined.duration END DESC,
    combined.created_at DESC
LIMIT sqlc.arg(lim)
OFFSET sqlc.arg(off);

-- name: GetStitchExportFile :one
-- Lookup a completed stitch export for use as a source.
SELECT id, status, file_path, duration_seconds, title, (superseded_at IS NOT NULL)::boolean AS superseded
FROM stitch_jobs
WHERE id = sqlc.arg(id);

-- name: GetStitchExportStats :one
SELECT
    COUNT(*) FILTER (WHERE status = 'queued') AS queued_count,
    COUNT(*) FILTER (WHERE status = 'processing') AS processing_count,
    COUNT(*) FILTER (WHERE status = 'ready' AND superseded_at IS NULL) AS ready_count,
    COUNT(*) FILTER (WHERE status = 'error') AS error_count,
    COALESCE(SUM(size_bytes) FILTER (WHERE status = 'ready' AND superseded_at IS NULL), 0)::bigint AS total_size_bytes
FROM stitch_jobs
WHERE COALESCE(render_kind, 'export') = 'export';

-- name: ListStitchExportsForAdmin :many
SELECT
    id,
    project_id,
    title,
    status,
    format,
    quality,
    COALESCE(render_kind, 'export') AS render_kind,
    file_path,
    size_bytes,
    progress_pct,
    attempts,
    last_error,
    created_at
FROM stitch_jobs
WHERE COALESCE(render_kind, 'export') = 'export'
ORDER BY created_at DESC
LIMIT sqlc.arg(lim) OFFSET sqlc.arg(off);

-- name: CountStitchExports :one
SELECT COUNT(*) FROM stitch_jobs WHERE COALESCE(render_kind, 'export') = 'export';

-- name: ListStitchExportFilesByStatus :many
SELECT id, file_path FROM stitch_jobs
WHERE COALESCE(render_kind, 'export') = 'export'
  AND status = sqlc.arg(status);

-- name: DeleteStitchJob :exec
DELETE FROM stitch_jobs WHERE id = sqlc.arg(id);

-- name: DeleteAllStitchExports :exec
DELETE FROM stitch_jobs WHERE COALESCE(render_kind, 'export') = 'export';

-- name: DeleteStitchExportsByStatus :exec
DELETE FROM stitch_jobs
WHERE COALESCE(render_kind, 'export') = 'export'
  AND status = sqlc.arg(status);

-- name: RequeueStitchJob :exec
UPDATE stitch_jobs
SET status = 'queued',
    file_path = '',
    size_bytes = 0,
    locked_at = NULL,
    locked_by = NULL,
    progress_pct = 0,
    started_at = NULL,
    finished_at = NULL,
    last_error = 'Requeued by admin',
    updated_at = NOW()
WHERE id = sqlc.arg(id);

-- name: RequeueAllErrorStitchExports :exec
UPDATE stitch_jobs
SET status = 'queued',
    locked_at = NULL,
    locked_by = NULL,
    progress_pct = 0,
    last_error = 'Requeued by admin',
    updated_at = NOW()
WHERE COALESCE(render_kind, 'export') = 'export'
  AND status = 'error';


-- name: UpdateStitchJobLogTail :exec
UPDATE stitch_jobs SET log_tail=sqlc.arg(log_tail), updated_at=NOW() WHERE id=sqlc.arg(id) AND status='processing';

-- name: UpdateStitchJobPosterPath :exec
UPDATE stitch_jobs SET poster_path=sqlc.arg(poster_path), updated_at=NOW() WHERE id=sqlc.arg(id) AND status IN ('processing','ready');






-- name: InsertStitchJobEvent :exec
INSERT INTO stitch_job_events(job_id,kind,detail,author_kind,author_id,author_name)
VALUES(sqlc.narg(job_id),sqlc.arg(kind),sqlc.arg(detail),sqlc.arg(author_kind),sqlc.narg(author_id),sqlc.narg(author_name));
-- name: AckCancelledStitchJob :exec
UPDATE stitch_jobs SET pid=NULL,locked_at=NULL,locked_by=NULL,finished_at=now(),updated_at=now()
WHERE id=sqlc.arg(id) AND status='cancelled';
