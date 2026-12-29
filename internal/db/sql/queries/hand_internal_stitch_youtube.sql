-- Queries moved out of internal/stitch/youtube.go.
-- The SQL text matches the previous Go statement.

-- source: inline:SetYouTube
-- name: YoutubeSetYouTube :execrows
UPDATE stitch_projects SET description=$3, tags=$4, updated_at=NOW() WHERE id=$1 AND created_by=$2;

-- source: inline:SetYouTube
-- name: YoutubeSetYouTube2 :one
SELECT pg_notify('stitch_projects_changed', $1);

-- source: inline:SetYouTubePackaging
-- name: YoutubeSetYouTubePackaging :execrows
UPDATE stitch_projects SET description=$3, tags=$4, youtube_chapters=$5::jsonb, youtube_playlist=$6, updated_at=NOW() WHERE id=$1 AND created_by=$2;

-- source: inline:SetYouTubePackaging
-- name: YoutubeSetYouTubePackaging2 :one
SELECT pg_notify('stitch_projects_changed', $1);
