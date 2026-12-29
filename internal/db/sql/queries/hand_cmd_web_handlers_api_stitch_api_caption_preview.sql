-- Queries moved out of cmd/web/handlers/api/stitch_api/caption_preview.go.
-- The SQL text matches the previous Go statement.

-- source: inline:captionPresetOptions
-- name: CaptionPreviewCaptionPresetOptions :many
SELECT id::text,name,coalesce(show_creator_id::text,'') FROM caption_presets WHERE created_by=$1 ORDER BY show_creator_id NULLS FIRST,lower(name);
