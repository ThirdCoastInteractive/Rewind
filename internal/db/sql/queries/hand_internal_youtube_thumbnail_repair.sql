-- Queries moved out of internal/youtube/thumbnail_repair.go.
-- The SQL text matches the previous Go statement.

-- source: inline:projectPublishThumbnail
-- name: ThumbnailRepairProjectPublishThumbnail :one
SELECT COALESCE(selected.asset_id, fallback.asset_id), COALESCE(p.thumbnail_path,'') FROM stitch_projects p
	LEFT JOIN stitch_thumbnails selected ON selected.id=p.thumbnail_id AND selected.project_id=p.id AND selected.status='rendered'
	LEFT JOIN LATERAL (SELECT t.asset_id FROM stitch_thumbnails t WHERE t.project_id=p.id AND t.status='rendered' AND (t.size_preset=$2 OR ($2='yt' AND t.size_preset='long')) ORDER BY t.updated_at DESC LIMIT 1) fallback ON true WHERE p.id=$1;

-- source: inline:RepairThumbnail
-- name: ThumbnailRepairRepairThumbnail :exec
UPDATE youtube_uploads SET last_error=$3, updated_at=now() WHERE export_kind=$1 AND export_id=$2 AND (last_error='' OR last_error LIKE 'thumbnail was not set%');
