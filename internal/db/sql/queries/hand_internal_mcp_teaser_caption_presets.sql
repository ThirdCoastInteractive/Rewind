-- Queries moved out of internal/mcp/teaser_caption_presets.go.
-- The SQL text matches the previous Go statement.

-- source: inline:listCaptionPresets
-- name: TeaserCaptionPresetsListCaptionPresets :many
SELECT id::text,name,show_creator_id::text,style,updated_at::text FROM caption_presets WHERE created_by=$1 AND ($2::uuid IS NULL OR show_creator_id IS NULL OR show_creator_id=$2) ORDER BY show_creator_id NULLS FIRST,lower(name);

-- source: inline:saveCaptionPreset
-- name: TeaserCaptionPresetsSaveCaptionPreset :one
SELECT id::text,updated_at::text FROM caption_presets WHERE id=$1 AND created_by=$2;

-- source: inline:saveCaptionPreset
-- name: TeaserCaptionPresetsSaveCaptionPreset2 :one
SELECT id::text,updated_at::text FROM caption_presets WHERE created_by=$1 AND show_creator_id IS NOT DISTINCT FROM $2::uuid AND lower(btrim(regexp_replace(name, '[-[:space:]]+', ' ', 'g')))=lower(btrim(regexp_replace($3, '[-[:space:]]+', ' ', 'g')));

-- source: inline:saveCaptionPreset
-- name: TeaserCaptionPresetsSaveCaptionPreset3 :one
SELECT EXISTS(SELECT 1 FROM caption_presets WHERE created_by=$1 AND show_creator_id IS NOT DISTINCT FROM $2::uuid AND lower(btrim(regexp_replace(name, '[-[:space:]]+', ' ', 'g')))=lower(btrim(regexp_replace($3, '[-[:space:]]+', ' ', 'g'))) AND ($4::uuid IS NULL OR id<>$4));

-- source: inline:saveCaptionPreset
-- name: TeaserCaptionPresetsSaveCaptionPreset4 :one
UPDATE caption_presets SET show_creator_id=$3,name=$4,style=$5,updated_at=now() WHERE id=$1 AND created_by=$2 AND updated_at=$6::timestamptz RETURNING id::text,updated_at::text;

-- source: inline:saveCaptionPreset
-- name: TeaserCaptionPresetsSaveCaptionPreset5 :one
INSERT INTO caption_presets(created_by,show_creator_id,name,style) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING RETURNING id::text,updated_at::text;

-- source: inline:deleteCaptionPreset
-- name: TeaserCaptionPresetsDeleteCaptionPreset :one
SELECT name,updated_at::text FROM caption_presets WHERE id=$1 AND created_by=$2;

-- source: inline:deleteCaptionPreset
-- name: TeaserCaptionPresetsDeleteCaptionPreset2 :execrows
DELETE FROM caption_presets WHERE id=$1 AND created_by=$2 AND updated_at=$3::timestamptz;
