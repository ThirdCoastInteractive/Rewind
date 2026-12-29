-- name: ListEditorialRecordings :many
SELECT jsonb_build_object(
 'id',v.id,'title',v.title,'duration_seconds',v.duration_seconds,
 'uploader',v.uploader,'upload_date',v.upload_date,'added_at',v.created_at,
 'channel_id',ch.id,'channel',ch.uploader,'creator_id',cr.id,
 'creator',cr.name,'show_id',sh.id,'show',sh.name
)::jsonb AS recording
FROM videos v
LEFT JOIN channels ch ON ch.id=v.channel_row_id
LEFT JOIN creators cr ON cr.id=ch.creator_id
LEFT JOIN LATERAL (
 SELECT c.id,c.name FROM effective_video_shows x
 JOIN creators c ON c.id=x.show_creator_id
 WHERE x.video_id=v.id AND x.source<>'channel'
 ORDER BY x.source,x.created_at,c.id LIMIT 1
) sh ON true
WHERE v.deleted_at IS NULL AND (
 sqlc.arg(search)::text='' OR concat_ws(' ',v.title,v.uploader,ch.uploader,cr.name,sh.name,
 v.upload_date::text,v.created_at::date::text) ILIKE '%'||sqlc.arg(search)::text||'%'
)
ORDER BY coalesce(v.upload_date,v.created_at::date) DESC, v.created_at DESC,v.id
LIMIT sqlc.arg(page_size) OFFSET sqlc.arg(page_offset);

-- name: LatestEditorialEventID :one
SELECT coalesce(max(id),0)::bigint FROM editorial_events WHERE user_id=sqlc.arg(user_id);

-- name: ListEditorialActivity :many
SELECT id,job_id,operation FROM editorial_events
WHERE user_id=sqlc.arg(user_id) AND id>sqlc.arg(cursor_id)
ORDER BY id LIMIT 100;
