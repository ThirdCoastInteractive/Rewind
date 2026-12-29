-- Queries moved out of internal/videoshows/service.go.
-- The SQL text matches the previous Go statement.

-- source: inline:LinkBatch
-- name: ServiceLinkBatch :one
SELECT source,confidence,episode_number,episode_date FROM video_shows WHERE video_id=$1 AND show_creator_id=$2;

-- source: inline:LinkBatch
-- name: ServiceLinkBatch2 :exec
INSERT INTO video_shows(video_id,show_creator_id,source,confidence,episode_number,episode_date,created_by) VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(video_id,show_creator_id) DO UPDATE SET source=EXCLUDED.source,confidence=EXCLUDED.confidence,episode_number=EXCLUDED.episode_number,episode_date=EXCLUDED.episode_date,created_by=EXCLUDED.created_by;

-- source: inline:Link
-- name: ServiceLink :one
SELECT source,confidence,episode_number,episode_date FROM video_shows WHERE video_id=$1 AND show_creator_id=$2;

-- source: inline:Link
-- name: ServiceLink2 :exec
INSERT INTO video_shows(video_id,show_creator_id,source,confidence,episode_number,episode_date,created_by)
VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(video_id,show_creator_id) DO UPDATE SET source=EXCLUDED.source,confidence=EXCLUDED.confidence,episode_number=EXCLUDED.episode_number,episode_date=EXCLUDED.episode_date,created_by=EXCLUDED.created_by;

-- source: inline:planLink
-- name: ServicePlanLink :one
SELECT source,confidence,episode_number,episode_date FROM video_shows WHERE video_id=$1 AND show_creator_id=$2;

-- source: inline:Unlink
-- name: ServiceUnlink :one
SELECT EXISTS(SELECT 1 FROM video_shows WHERE video_id=$1 AND show_creator_id=$2);

-- source: inline:Unlink
-- name: ServiceUnlink2 :exec
DELETE FROM video_shows WHERE video_id=$1 AND show_creator_id=$2;

-- source: inline:planUnlink
-- name: ServicePlanUnlink :one
SELECT EXISTS(SELECT 1 FROM video_shows WHERE video_id=$1 AND show_creator_id=$2);

-- source: inline:ReplaceLegacy
-- name: ServiceReplaceLegacy :exec
DELETE FROM video_shows WHERE video_id=$1;

-- source: inline:ReplaceLegacy
-- name: ServiceReplaceLegacy2 :exec
INSERT INTO video_shows(video_id,show_creator_id,source,created_by) VALUES($1,$2,'manual',$3);

-- source: inline:ReplaceLegacy
-- name: ServiceReplaceLegacy3 :exec
UPDATE videos SET show_creator_id=$2,updated_at=NOW() WHERE id=$1 AND tenant_id=$3;

-- source: inline:videoTenant
-- name: ServiceVideoTenant :one
SELECT tenant_id FROM videos WHERE id=$1 AND tenant_id=$2 AND deleted_at IS NULL;

-- source: inline:validateShow
-- name: ServiceValidateShow :one
SELECT EXISTS(SELECT 1 FROM creators WHERE id=$1 AND archived_at IS NULL);

-- source: inline:explicitCount
-- name: ServiceExplicitCount :one
SELECT count(*)::int FROM video_shows WHERE video_id=$1;

-- source: inline:lockVideo
-- name: ServiceLockVideo :one
SELECT tenant_id FROM videos WHERE id=$1 AND tenant_id=$2 AND deleted_at IS NULL FOR UPDATE;

-- source: inline:lockVideoRead
-- name: ServiceLockVideoRead :one
SELECT tenant_id FROM videos WHERE id=$1 AND tenant_id=$2 AND deleted_at IS NULL;

-- source: inline:syncLegacyCache
-- name: ServiceSyncLegacyCache :exec
UPDATE videos SET show_creator_id=(SELECT video_shows.show_creator_id FROM video_shows WHERE video_shows.video_id=$1 ORDER BY video_shows.created_at,video_shows.show_creator_id LIMIT 1),updated_at=NOW() WHERE videos.id=$1 AND videos.show_creator_id IS DISTINCT FROM (SELECT video_shows.show_creator_id FROM video_shows WHERE video_shows.video_id=$1 ORDER BY video_shows.created_at,video_shows.show_creator_id LIMIT 1);
