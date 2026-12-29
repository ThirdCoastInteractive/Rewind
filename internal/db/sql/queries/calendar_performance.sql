-- name: CalendarSeriesRows :many
SELECT s.id::text AS id, s.channel_id::text AS channel_id, s.name, s.status, s.human_locked,
       s.rrule, s.format, s.source, s.filter, s.title_template, s.description_template,
       s.playlist_id, s.tags, s.thumbnail_style, s.end_screen, s.lead_time_h, s.censor, s.version,
       o.next_at, COALESCE(o.open_count_7d, 0)::int AS open_count_7d
FROM series s
LEFT JOIN LATERAL (
    SELECT min(occ.scheduled_at)::timestamptz AS next_at,
           count(*) FILTER (WHERE occ.scheduled_at < now() + interval '7 days') AS open_count_7d
    FROM series_occurrences occ
    WHERE occ.series_id = s.id AND occ.state = 'open' AND occ.scheduled_at >= now()
) o ON true
WHERE (sqlc.arg(channel_filter)::text = '' OR s.channel_id = NULLIF(sqlc.arg(channel_filter)::text, '')::uuid)
  AND (sqlc.arg(series_filter)::text = '' OR s.id = NULLIF(sqlc.arg(series_filter)::text, '')::uuid)
  AND (cardinality(sqlc.arg(statuses)::text[]) = 0 OR s.status = ANY(sqlc.arg(statuses)::text[]))
ORDER BY s.name;

-- name: CalendarInsertOccurrences :execrows
WITH active_series AS (
    SELECT id FROM series WHERE id = sqlc.arg(series_id)::text::uuid AND status = 'active' FOR SHARE
)
INSERT INTO series_occurrences (series_id, scheduled_at, original_at)
SELECT active_series.id, slot.at, slot.at
FROM active_series CROSS JOIN unnest(sqlc.arg(instants)::timestamptz[]) AS slot(at)
ON CONFLICT (series_id, original_at) DO NOTHING;

-- name: CalendarSeriesRule :one
SELECT rrule, filter, lead_time_h, status, channel_id::text AS channel_id
FROM series
WHERE id = sqlc.arg(series_id)::text::uuid;

-- name: CalendarSeriesNeeds :many
SELECT s.id::text AS series_id, s.name, s.format, s.filter,
       o.id::text AS occurrence_id, o.scheduled_at
FROM series_occurrences o
JOIN series s ON s.id = o.series_id
WHERE s.channel_id = sqlc.arg(channel_id)::text::uuid AND s.status = 'active' AND o.state = 'open'
  AND (sqlc.arg(series_id)::text = '' OR s.id = NULLIF(sqlc.arg(series_id)::text, '')::uuid)
  AND o.scheduled_at >= now()
  AND o.scheduled_at < now() + make_interval(days => sqlc.arg(within_days)::int)
ORDER BY s.name, o.scheduled_at;

-- name: CalendarQueueProjects :many
SELECT p.id::text AS id, COALESCE(p.title, '') AS title,
       COALESCE(p.document, '{}'::jsonb) AS document, COALESCE(p.segments, '[]'::jsonb) AS segments
FROM stitch_projects p
WHERE p.archived_at IS NULL AND p.review_status = 'upload' AND p.revision = p.upload_ready_revision
  AND ((p.thumbnail_ready_id = p.thumbnail_id AND EXISTS (
      SELECT 1 FROM stitch_thumbnails t
      WHERE t.id = p.thumbnail_id AND t.status = 'rendered' AND t.rev = p.thumbnail_ready_rev
  )) IS TRUE) <> sqlc.arg(awaiting_cover)::boolean
  AND COALESCE(p.youtube_video_id, '') = ''
  AND NOT EXISTS (
      SELECT 1 FROM calendar_items c
      WHERE c.project_id = p.id AND c.status <> 'failed' AND c.publish_at IS NOT NULL
  )
ORDER BY p.updated_at DESC, p.id
LIMIT sqlc.arg(candidate_limit)::int;

-- name: CalendarQueueShows :many
SELECT DISTINCT ON (vs.video_id) vs.video_id::text AS video_id, c.id::text AS show_id, c.name AS show_name
FROM video_shows vs
JOIN creators c ON c.id = vs.show_creator_id
WHERE vs.video_id = ANY(sqlc.arg(video_ids)::uuid[])
ORDER BY vs.video_id, c.id;

-- name: CalendarQueueDuplicates :many
SELECT src::text AS project_id,
       hit.project_id::text AS duplicate_id,
       COALESCE(hit.overlap_us, 0)::bigint AS overlap_us,
       COALESCE(hit.fraction, 0)::float8 AS fraction,
       COALESCE(hit.video_id::text, '')::text AS video_id,
       COALESCE(hit.video_title, '')::text AS video_title
FROM unnest(sqlc.arg(project_ids)::uuid[]) AS src
JOIN LATERAL stitch_footage_overlap(src) AS hit ON true;
