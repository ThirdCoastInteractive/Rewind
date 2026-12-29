-- name: CalendarClearPreview :one
WITH future AS (
    SELECT i.*, (i.status IN ('planned', 'failed') AND COALESCE(i.youtube_video_id, '') = ''
        AND NOT EXISTS (SELECT 1 FROM youtube_uploads u WHERE u.project_id = i.project_id
            AND u.status IN ('uploading', 'unknown', 'uploaded'))
        AND NOT EXISTS (SELECT 1 FROM stitch_projects p WHERE p.id = i.project_id AND COALESCE(p.youtube_video_id, '') <> '')) AS removable
    FROM calendar_items i WHERE i.channel_id = sqlc.arg(channel_id)::uuid AND i.publish_at >= sqlc.arg(from_at)::timestamptz
)
SELECT (SELECT count(*) FROM future WHERE removable)::int AS assignments,
       (SELECT count(*) FROM future WHERE NOT removable)::int AS protected,
       (SELECT count(*) FROM series WHERE channel_id = sqlc.arg(channel_id)::uuid AND status <> 'ended')::int AS series,
       (SELECT count(*) FROM cadence_rules WHERE channel_id = sqlc.arg(channel_id)::uuid AND enabled)::int AS posting_rules,
       (SELECT count(*) FROM series_occurrences o JOIN series s ON s.id = o.series_id
           WHERE s.channel_id = sqlc.arg(channel_id)::uuid AND o.scheduled_at >= sqlc.arg(from_at)::timestamptz AND o.state <> 'published'
             AND (o.calendar_item_id IS NULL OR o.calendar_item_id IN (SELECT id FROM future WHERE removable)
                  OR NOT EXISTS (SELECT 1 FROM calendar_items i WHERE i.id = o.calendar_item_id))
             AND NOT EXISTS (SELECT 1 FROM youtube_uploads u WHERE u.project_id = o.project_id AND u.status IN ('uploading', 'unknown', 'uploaded'))
             AND NOT EXISTS (SELECT 1 FROM stitch_projects p WHERE p.id = o.project_id AND COALESCE(p.youtube_video_id, '') <> ''))::int AS occurrences,
       (SELECT count(*) FROM slot_locks WHERE channel_id = sqlc.arg(channel_id)::uuid AND start_at >= sqlc.arg(from_at)::timestamptz)::int AS reservations;

-- name: CalendarLockSchedule :many
SELECT id FROM series WHERE channel_id = sqlc.arg(channel_id)::uuid ORDER BY id FOR UPDATE;

-- name: CalendarClearFuture :one
WITH removed_items AS (
    DELETE FROM calendar_items i
    WHERE i.channel_id = sqlc.arg(channel_id)::uuid AND i.publish_at >= sqlc.arg(from_at)::timestamptz
      AND i.status IN ('planned', 'failed') AND COALESCE(i.youtube_video_id, '') = ''
      AND NOT EXISTS (SELECT 1 FROM youtube_uploads u WHERE u.project_id = i.project_id AND u.status IN ('uploading', 'unknown', 'uploaded'))
      AND NOT EXISTS (SELECT 1 FROM stitch_projects p WHERE p.id = i.project_id AND COALESCE(p.youtube_video_id, '') <> '')
    RETURNING i.*
), ended_series AS (
    UPDATE series SET status = 'ended', version = version + 1, updated_at = now()
    WHERE channel_id = sqlc.arg(channel_id)::uuid AND status <> 'ended' AND sqlc.arg(stop_recurring)::boolean
    RETURNING id
), stopped_rules AS (
    UPDATE cadence_rules SET enabled = false
    WHERE channel_id = sqlc.arg(channel_id)::uuid AND enabled AND sqlc.arg(stop_recurring)::boolean
    RETURNING id
), removed_occurrences AS (
    DELETE FROM series_occurrences o USING series s
    WHERE o.series_id = s.id AND s.channel_id = sqlc.arg(channel_id)::uuid
      AND o.scheduled_at >= sqlc.arg(from_at)::timestamptz AND o.state <> 'published'
      AND sqlc.arg(stop_recurring)::boolean
      AND (o.calendar_item_id IS NULL OR o.calendar_item_id IN (SELECT id FROM removed_items)
           OR NOT EXISTS (SELECT 1 FROM calendar_items i WHERE i.id = o.calendar_item_id))
      AND NOT EXISTS (SELECT 1 FROM youtube_uploads u WHERE u.project_id = o.project_id AND u.status IN ('uploading', 'unknown', 'uploaded'))
      AND NOT EXISTS (SELECT 1 FROM stitch_projects p WHERE p.id = o.project_id AND COALESCE(p.youtube_video_id, '') <> '')
    RETURNING o.*
), released_occurrences AS (
    UPDATE series_occurrences SET state = 'open', project_id = NULL, calendar_item_id = NULL,
        version = version + 1, need_emitted = false
    WHERE calendar_item_id IN (SELECT id FROM removed_items) AND NOT sqlc.arg(stop_recurring)::boolean
    RETURNING id
), removed_locks AS (
    DELETE FROM slot_locks WHERE channel_id = sqlc.arg(channel_id)::uuid
      AND start_at >= sqlc.arg(from_at)::timestamptz AND sqlc.arg(stop_recurring)::boolean
    RETURNING *
), audit AS (
    INSERT INTO calendar_activity(actor, action, target_type, target_ref, before, after, note)
    SELECT sqlc.arg(actor)::text, 'calendar.cleared', 'channel', sqlc.arg(channel_id)::text,
        jsonb_build_object('assignments', COALESCE((SELECT jsonb_agg(r) FROM removed_items r), '[]'),
            'occurrences', COALESCE((SELECT jsonb_agg(r) FROM removed_occurrences r), '[]'),
            'reservations', COALESCE((SELECT jsonb_agg(r) FROM removed_locks r), '[]')),
        jsonb_build_object('from_at', sqlc.arg(from_at)::timestamptz, 'stop_recurring', sqlc.arg(stop_recurring)::boolean),
        'Cleared future calendar'
    RETURNING id
)
SELECT (SELECT count(*) FROM removed_items)::int AS assignments,
       (SELECT count(*) FROM ended_series)::int AS series,
       (SELECT count(*) FROM stopped_rules)::int AS posting_rules,
       (SELECT count(*) FROM removed_occurrences)::int AS occurrences,
       (SELECT count(*) FROM removed_locks)::int AS reservations,
       (SELECT id FROM audit) AS activity_id;
