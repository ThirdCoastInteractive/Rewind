-- Queries moved out of internal/stitch/caption_presets.go.
-- The SQL text matches the previous Go statement.

-- source: inline:ValidateCaptionPresetShow
-- name: CaptionPresetsValidateCaptionPresetShow :one
SELECT EXISTS (
		SELECT 1 FROM creators c
		WHERE c.id=$1 AND c.archived_at IS NULL
		  AND NOT EXISTS (
			SELECT 1 FROM people p WHERE p.creator_id=c.id OR (
				p.merged_into IS NULL AND NOT p.hidden AND btrim(c.name)<>'' AND
				(lower(btrim(p.name))=lower(btrim(c.name)) OR EXISTS (
					SELECT 1 FROM unnest(p.aliases) AS alias WHERE btrim(alias)<>'' AND lower(btrim(alias))=lower(btrim(c.name))
				))
			)
		  )
		  AND (EXISTS(SELECT 1 FROM person_shows h WHERE h.show_creator_id=c.id) OR
		       (SELECT count(*) FROM channels ch WHERE ch.creator_id=c.id)>=2)
	);

-- source: inline:ResolveCaptionPreset
-- name: CaptionPresetsResolveCaptionPreset :many
SELECT name,show_creator_id::text,style FROM caption_presets WHERE created_by=$1;
