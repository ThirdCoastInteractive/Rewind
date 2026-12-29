-- name: GetVideoShowTenant :one
SELECT tenant_id
FROM videos
WHERE id = sqlc.arg(video_id);

-- name: ListExplicitVideoShows :many
SELECT video_id, show_creator_id, source, confidence, episode_number,
       episode_date, created_by, created_at
FROM video_shows
WHERE video_id = sqlc.arg(video_id)
ORDER BY created_at, show_creator_id;

-- name: ListEffectiveVideoShows :many
SELECT video_id, show_creator_id, source, confidence, episode_number,
       episode_date, created_by, created_at
FROM effective_video_shows
WHERE video_id = sqlc.arg(video_id)
ORDER BY source, created_at NULLS LAST, show_creator_id;

-- name: ListEffectiveShowsForVideo :many
SELECT e.video_id, e.show_creator_id, c.name AS show_name, e.source,
       e.confidence, e.episode_number, e.episode_date, e.created_by, e.created_at
FROM effective_video_shows e
JOIN creators c ON c.id=e.show_creator_id
WHERE e.video_id=sqlc.arg(video_id)
ORDER BY e.created_at NULLS LAST,e.show_creator_id;

-- name: ListEffectiveShowsForVideos :many
SELECT e.video_id, e.show_creator_id, c.name AS show_name, e.source,
       e.confidence, e.episode_number, e.episode_date, e.created_by, e.created_at
FROM effective_video_shows e
JOIN creators c ON c.id=e.show_creator_id
WHERE e.video_id=ANY(sqlc.arg(video_ids)::uuid[])
ORDER BY e.video_id,e.created_at NULLS LAST,e.show_creator_id;

-- name: ListShowVideos :many
SELECT v.id,v.title,v.upload_date,v.duration_seconds,v.uploader,
       ch.id AS channel_row_id,ch.uploader AS channel_name,
       e.source AS link,e.source,e.confidence,e.episode_number,e.episode_date,v.created_at
FROM effective_video_shows e
JOIN videos v ON v.id=e.video_id AND v.deleted_at IS NULL
LEFT JOIN channels ch ON ch.id=v.channel_row_id
WHERE e.show_creator_id=sqlc.arg(show_creator_id)
  AND (sqlc.arg(include_channel)::boolean OR e.source<>'channel')
  AND (sqlc.narg(tenant_id)::uuid IS NULL OR v.tenant_id=sqlc.narg(tenant_id))
ORDER BY v.created_at DESC,v.id
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: CountShowVideos :one
SELECT count(*)::bigint
FROM effective_video_shows e
JOIN videos v ON v.id=e.video_id AND v.deleted_at IS NULL
WHERE e.show_creator_id=sqlc.arg(show_creator_id)
  AND (sqlc.arg(include_channel)::boolean OR e.source<>'channel')
  AND (sqlc.narg(tenant_id)::uuid IS NULL OR v.tenant_id=sqlc.narg(tenant_id));

-- name: ListChannelVideosForShowLink :many
SELECT id,title,tenant_id FROM videos
WHERE channel_row_id=sqlc.arg(channel_id)
  AND (sqlc.narg(tenant_id)::uuid IS NULL OR tenant_id=sqlc.narg(tenant_id))
  AND deleted_at IS NULL
ORDER BY created_at DESC,id
LIMIT sqlc.arg(row_limit);

-- name: ListShowTitleSourceChannels :many
SELECT c.id,c.platform,c.uploader,c.identity_key,c.canonical_url, ARRAY(
    SELECT v.id FROM videos v
    WHERE sqlc.arg(check_video_access)::boolean
      AND v.channel_row_id=c.id AND v.deleted_at IS NULL
      AND (sqlc.narg(tenant_id)::uuid IS NULL OR v.tenant_id=sqlc.narg(tenant_id))
)::uuid[] AS video_ids
FROM channels c
WHERE c.deleted_at IS NULL AND EXISTS (
    SELECT 1 FROM videos v
    WHERE v.channel_row_id=c.id AND v.deleted_at IS NULL
      AND (sqlc.narg(tenant_id)::uuid IS NULL OR v.tenant_id=sqlc.narg(tenant_id))
)
ORDER BY lower(COALESCE(NULLIF(c.uploader,''),c.identity_key)), c.platform, c.id;
