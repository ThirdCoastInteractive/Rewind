-- Queries moved out of internal/mcp/project_variants_mcp.go.
-- The SQL text matches the previous Go statement.

-- source: inline:AttachProjectVariants
-- name: ProjectVariantsMcpAttachProjectVariants :one
SELECT COALESCE(variants, '{}'::jsonb), title, thumbnail_id FROM stitch_projects WHERE id=$1;
