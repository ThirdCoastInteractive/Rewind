-- Queries moved out of internal/exportq/snapshot.go.
-- The SQL text matches the previous Go statement.

-- source: snapshotSQL
-- name: Snapshot2 :one
WITH control AS (
  SELECT paused, concurrency, memory_limit_bytes,
    (SELECT COALESCE(MAX(id), 0) FROM stitch_job_events) AS max_event_id,
    (SELECT COALESCE(MAX(id), 0) FROM stitch_job_events WHERE kind IN ('reorder', 'priority', 'undo')) AS order_revision
  FROM export_queue_control
  WHERE id = true
),
joined AS MATERIALIZED (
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
    j.is_short AS is_short,
    j.queue_orientation AS orientation,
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
    j.size_bytes,
    j.loudness_lufs,
    COALESCE(j.poster_path, '') AS poster_path,
    COALESCE(j.last_error, '') AS last_error,
    j.created_by::text AS owner_id, j.created_by_agent,
    COALESCE(u.user_name, '') AS owner_name,
    CASE
      WHEN jsonb_typeof(j.censor_result) = 'object' THEN j.censor_result - 'spans'
      ELSE j.censor_result
    END AS censor_result,
    CASE WHEN COALESCE(j.render_kind, 'export') IN ('frame', 'preview') THEN 'frames' ELSE 'exports' END AS lane_name,
    p.folder_id AS project_folder_id
  FROM stitch_jobs j
  LEFT JOIN stitch_projects p ON p.id = j.project_id
  LEFT JOIN users u ON u.id = j.created_by
  WHERE ($8::uuid IS NULL OR j.created_by = $8)
    AND j.status::text IN ('processing', 'queued', 'ready', 'error', 'cancelled')
),
base AS (
  SELECT joined.*,
    (
      ($2::text = '' OR kind = $2)
      AND ($3::uuid IS NULL OR project_id::uuid = $3)
      AND ($4::uuid IS NULL OR project_folder_id = $4)
      AND ($5::text = '' OR orientation = $5)
      AND ($6::timestamptz IS NULL OR created_at >= $6)
      AND ($7::text = '' OR title ILIKE '%' || $7 || '%' OR project_title ILIKE '%' || $7 || '%' OR id ILIKE $7 || '%')
    ) AS in_filter,
    ($1::text = 'all' OR ($1 = 'exports' AND kind = 'export') OR ($1 = 'frames' AND kind IN ('frame', 'preview'))) AS lane_match
  FROM joined
),
ranked AS (
  SELECT base.*, (in_filter AND lane_match) AS in_page
  FROM base
),
numbered AS (
  SELECT ranked.*,
    row_number() OVER (
      PARTITION BY status
      ORDER BY priority ASC, queue_pos ASC NULLS LAST,
        CASE WHEN kind = 'export' THEN 0 ELSE 1 END,
        CASE WHEN is_short THEN 0 ELSE 1 END,
        created_at ASC, id ASC
    ) AS claim_rn,
    row_number() OVER (
      PARTITION BY status, in_page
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
  FROM ranked
),
visible AS (
  SELECT * FROM numbered
  WHERE (status = 'processing' AND in_filter)
     OR (in_page AND status = 'queued' AND page_rn <= $9::int)
     OR (in_page AND status = 'ready' AND page_rn <= $10::int)
     OR (in_page AND status = 'error' AND page_rn <= $11::int)
     OR (in_page AND status = 'cancelled' AND page_rn <= $12::int)
)
SELECT
  c.paused,
  c.concurrency,
  c.memory_limit_bytes,
  c.max_event_id,
  c.order_revision,
  COALESCE(tot.totals, '{}'::jsonb),
  COALESCE(jobs.jobs, '[]'::jsonb),
  oldest.oldest_queued_at
FROM control c
CROSS JOIN (
  SELECT COALESCE(jsonb_object_agg(lane_name, by_status), '{}'::jsonb) AS totals
  FROM (
    SELECT lane_name, jsonb_object_agg(status, cnt) AS by_status
    FROM (
      SELECT lane_name, status, count(*)::bigint AS cnt
      FROM base
      WHERE in_filter
      GROUP BY lane_name, status
    ) counts
    GROUP BY lane_name
  ) lanes
) tot
CROSS JOIN (
  SELECT COALESCE(jsonb_agg(to_jsonb(v) ORDER BY
    CASE v.status WHEN 'processing' THEN 0 WHEN 'queued' THEN 1 WHEN 'ready' THEN 2 WHEN 'error' THEN 3 ELSE 4 END,
    v.page_rn,
    v.id
  ), '[]'::jsonb) AS jobs
  FROM visible v
) jobs
CROSS JOIN (
  SELECT min(created_at) AS oldest_queued_at
  FROM base
  WHERE in_filter AND status = 'queued'
) oldest;
