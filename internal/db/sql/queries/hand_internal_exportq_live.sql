-- Queries moved out of internal/exportq/live.go.
-- The SQL text matches the previous Go statement.

-- source: liveCountSQL
-- name: LiveCount :many
SELECT
  CASE WHEN COALESCE(j.render_kind, 'export') IN ('frame', 'preview') THEN 'frames' ELSE 'exports' END AS lane_name,
  j.status::text AS status,
  count(*)::bigint AS n
FROM stitch_jobs j
LEFT JOIN stitch_projects p ON p.id = j.project_id
WHERE j.status::text IN ('processing', 'queued', 'ready', 'error', 'cancelled')
  AND ($1::uuid IS NULL OR j.created_by = $1)
  AND ($2::text = '' OR COALESCE(j.render_kind, 'export') = $2)
  AND ($3::uuid IS NULL OR j.project_id = $3)
  AND ($4::uuid IS NULL OR p.folder_id = $4)
  AND ($5::text = '' OR j.queue_orientation = $5)
  AND ($6::timestamptz IS NULL OR j.created_at >= $6)
  AND ($7::text = '' OR j.title ILIKE '%' || $7 || '%' OR COALESCE(p.title, '') ILIKE '%' || $7 || '%' OR j.id::text ILIKE $7 || '%')
GROUP BY 1, 2;

-- source: liveProgressSQL
-- name: LiveProgress :many
SELECT
  j.id::text,
  COALESCE(j.stage, ''),
  j.progress_pct,
  j.progress_out_us,
  j.progress_speed,
  j.started_at,
  j.created_at,
  COALESCE(j.duration_seconds, CASE
    WHEN j.range_end_us > j.range_start_us THEN (j.range_end_us - j.range_start_us)::float8 / 1000000
    ELSE 0
  END)
FROM stitch_jobs j
LEFT JOIN stitch_projects p ON p.id = j.project_id
WHERE j.status = 'processing'
  AND ($1::uuid IS NULL OR j.created_by = $1)
  AND ($2::text = '' OR COALESCE(j.render_kind, 'export') = $2)
  AND ($3::uuid IS NULL OR j.project_id = $3)
  AND ($4::uuid IS NULL OR p.folder_id = $4)
  AND ($5::text = '' OR j.queue_orientation = $5)
  AND ($6::timestamptz IS NULL OR j.created_at >= $6)
  AND ($7::text = '' OR j.title ILIKE '%' || $7 || '%' OR COALESCE(p.title, '') ILIKE '%' || $7 || '%' OR j.id::text ILIKE $7 || '%')
ORDER BY j.created_at ASC, j.id ASC;

-- source: liveWindowSQL
-- name: LiveWindow :many
WITH filtered AS (
  SELECT
    j.id::text AS id,
    j.title,
    j.attempts,
    j.project_id::text AS project_id,
    COALESCE(p.title, '') AS project_title,
    COALESCE(j.render_kind, 'export') AS kind,
    j.status::text AS status,
    j.priority,
    j.queue_pos,
    COALESCE(j.is_short, false) AS is_short,
    COALESCE(j.queue_orientation, '') AS orientation,
    COALESCE(j.stage, '') AS stage,
    j.progress_pct,
    j.progress_out_us,
    j.progress_speed,
    j.started_at,
    j.last_progress_at,
    j.created_at,
    j.finished_at,
    COALESCE(j.duration_seconds, CASE
      WHEN j.range_end_us > j.range_start_us THEN (j.range_end_us - j.range_start_us)::float8 / 1000000
      ELSE 0
    END) AS duration_seconds,
    COALESCE(j.size_bytes, 0) AS size_bytes,
    j.loudness_lufs,
    COALESCE(j.poster_path, '') AS poster_path,
    COALESCE(j.last_error, '') AS last_error,
    j.created_by::text AS owner_id, j.created_by_agent,
    COALESCE(u.user_name, '') AS owner_name,
    (
      $8::text = 'all'
      OR ($8::text = 'exports' AND COALESCE(j.render_kind, 'export') = 'export')
      OR ($8::text = 'frames' AND COALESCE(j.render_kind, 'export') IN ('frame', 'preview'))
    ) AS lane_match
  FROM stitch_jobs j
  LEFT JOIN stitch_projects p ON p.id = j.project_id
  LEFT JOIN users u ON u.id = j.created_by
  WHERE j.status::text IN ('processing', 'queued', 'ready', 'error', 'cancelled')
    AND ($1::uuid IS NULL OR j.created_by = $1)
    AND ($2::text = '' OR COALESCE(j.render_kind, 'export') = $2)
    AND ($3::uuid IS NULL OR j.project_id = $3)
    AND ($4::uuid IS NULL OR p.folder_id = $4)
    AND ($5::text = '' OR j.queue_orientation = $5)
    AND ($6::timestamptz IS NULL OR j.created_at >= $6)
    AND ($7::text = '' OR j.title ILIKE '%' || $7 || '%' OR COALESCE(p.title, '') ILIKE '%' || $7 || '%' OR j.id::text ILIKE $7 || '%')
),
ranked AS (
  SELECT filtered.*,
    row_number() OVER (
      PARTITION BY status, lane_match
      ORDER BY priority ASC, queue_pos ASC NULLS LAST,
        CASE WHEN kind = 'export' THEN 0 ELSE 1 END,
        CASE WHEN is_short THEN 0 ELSE 1 END,
        created_at ASC, id ASC
    ) AS claim_rn,
    row_number() OVER (
      PARTITION BY status, lane_match
      ORDER BY
        CASE WHEN status = 'queued' THEN priority END ASC,
        CASE WHEN status = 'queued' THEN queue_pos END ASC NULLS LAST,
        CASE WHEN status = 'queued' AND kind = 'export' THEN 0 WHEN status = 'queued' THEN 1 END,
        CASE WHEN status = 'queued' AND is_short THEN 0 WHEN status = 'queued' THEN 1 END,
        CASE WHEN status = 'queued' THEN created_at END ASC,
        CASE WHEN status = 'queued' THEN id END ASC,
        COALESCE(finished_at, created_at) DESC,
        id ASC
    ) AS page_rn
  FROM filtered
)
SELECT
  id, title, attempts, project_id, project_title, kind, status, priority, queue_pos, is_short,
  orientation, stage, progress_pct, progress_out_us, progress_speed, started_at, last_progress_at,
  created_at, finished_at, duration_seconds, size_bytes, loudness_lufs, poster_path, last_error,
  owner_id, created_by_agent, owner_name, lane_match, claim_rn, page_rn
FROM ranked
WHERE status = 'processing'
   OR (lane_match AND status = 'queued' AND page_rn <= $9::int)
   OR (lane_match AND status = 'ready' AND page_rn <= $10::int)
   OR (lane_match AND status = 'error' AND page_rn <= $11::int)
   OR (lane_match AND status = 'cancelled' AND page_rn <= $12::int)
ORDER BY
  CASE status WHEN 'processing' THEN 0 WHEN 'queued' THEN 1 WHEN 'ready' THEN 2 WHEN 'error' THEN 3 ELSE 4 END,
  page_rn, id;

-- source: inline:Live
-- name: LiveLive :one
SELECT paused, concurrency, memory_limit_bytes,
		(SELECT COALESCE(MAX(id), 0) FROM stitch_job_events),
		(SELECT COALESCE(MAX(id), 0) FROM stitch_job_events WHERE kind IN ('reorder', 'priority', 'undo'))
		FROM export_queue_control WHERE id = true;
