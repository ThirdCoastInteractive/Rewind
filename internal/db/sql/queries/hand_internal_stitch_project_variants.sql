-- Queries moved out of internal/stitch/project_variants.go.
-- The SQL text matches the previous Go statement.

-- source: inline:SaveProjectVariant
-- name: ProjectVariantsSaveProjectVariant :one
SELECT COALESCE(variants, '{}'::jsonb) FROM stitch_projects WHERE id=$1 AND created_by=$2 FOR UPDATE;

-- source: inline:SaveProjectVariant
-- name: ProjectVariantsSaveProjectVariant2 :exec
UPDATE stitch_projects SET variants=$3::jsonb, updated_at=now() WHERE id=$1 AND created_by=$2;
