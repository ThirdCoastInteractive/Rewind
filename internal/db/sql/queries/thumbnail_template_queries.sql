-- name: UpsertThumbnailTemplate :one
INSERT INTO thumbnail_templates (key, name, description, tags, spec, preview_path)
VALUES (sqlc.arg(key), sqlc.arg(name), sqlc.arg(description), sqlc.arg(tags), sqlc.arg(spec), sqlc.arg(preview_path))
ON CONFLICT (key) DO UPDATE SET
    name = EXCLUDED.name,
    description = EXCLUDED.description,
    tags = EXCLUDED.tags,
    spec = EXCLUDED.spec,
    preview_path = CASE WHEN EXCLUDED.preview_path = '' THEN thumbnail_templates.preview_path ELSE EXCLUDED.preview_path END,
    version = thumbnail_templates.version + 1,
    updated_at = now()
RETURNING *;

-- name: GetThumbnailTemplate :one
SELECT * FROM thumbnail_templates WHERE key = sqlc.arg(key);

-- name: ListThumbnailTemplates :many
SELECT * FROM thumbnail_templates ORDER BY key;

-- name: DeleteThumbnailTemplate :execrows
DELETE FROM thumbnail_templates WHERE key = sqlc.arg(key);

-- name: UpsertShowTheme :one
INSERT INTO show_themes (key, name, show_creator_id, channel_id, body)
VALUES (sqlc.arg(key), sqlc.arg(name), sqlc.narg(show_creator_id), sqlc.narg(channel_id), sqlc.arg(body))
ON CONFLICT (key) DO UPDATE SET
    name = EXCLUDED.name,
    show_creator_id = EXCLUDED.show_creator_id,
    channel_id = EXCLUDED.channel_id,
    body = EXCLUDED.body,
    updated_at = now()
RETURNING *;

-- name: GetShowThemeByKey :one
SELECT * FROM show_themes WHERE key = sqlc.arg(key);

-- name: SeedShowTheme :one
WITH bindings AS (
    SELECT (SELECT id FROM creators WHERE id = sqlc.narg(show_creator_id)::uuid) AS creator_id,
           (SELECT id FROM channels WHERE id = sqlc.narg(channel_id)::uuid) AS channel_id
)
INSERT INTO show_themes (key, name, show_creator_id, channel_id, body)
SELECT sqlc.arg(key), sqlc.arg(name), creator_id, channel_id,
       sqlc.arg(body)::jsonb
       - CASE WHEN creator_id IS NULL THEN 'show_creator_id' ELSE '' END
       - CASE WHEN channel_id IS NULL THEN 'channel_id' ELSE '' END
FROM bindings
ON CONFLICT (key) DO UPDATE SET
    name = EXCLUDED.name,
    show_creator_id = EXCLUDED.show_creator_id,
    channel_id = EXCLUDED.channel_id,
    body = EXCLUDED.body,
    updated_at = now()
RETURNING *;

-- name: GetShowThemeForChannel :one
SELECT * FROM show_themes WHERE channel_id = sqlc.arg(channel_id) ORDER BY updated_at DESC LIMIT 1;

-- name: GetShowThemeForCreator :one
SELECT * FROM show_themes WHERE show_creator_id = sqlc.arg(show_creator_id) ORDER BY updated_at DESC LIMIT 1;

-- name: ListShowThemes :many
SELECT * FROM show_themes ORDER BY key;

-- name: DeleteShowTheme :execrows
DELETE FROM show_themes WHERE key = sqlc.arg(key);

-- name: InsertThumbnailTemplateUsage :exec
INSERT INTO thumbnail_template_usage (channel_id, template_key, project_id, video_id, aspect)
VALUES (sqlc.narg(channel_id), sqlc.arg(template_key), sqlc.narg(project_id), sqlc.narg(video_id), sqlc.arg(aspect));

-- name: ListRecentThumbnailTemplateKeys :many
SELECT template_key, aspect, project_id, video_id, created_at
FROM thumbnail_template_usage
WHERE channel_id = sqlc.arg(channel_id)
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(row_limit);

-- name: UpsertThumbnailAsset :one
INSERT INTO thumbnail_assets (kind, pack, key, path, mime, owner_id)
VALUES (sqlc.arg(kind), sqlc.arg(pack), sqlc.arg(key), sqlc.arg(path), sqlc.arg(mime), sqlc.narg(owner_id))
ON CONFLICT (kind, pack, key) DO UPDATE SET
    path = EXCLUDED.path,
    mime = EXCLUDED.mime,
    owner_id = EXCLUDED.owner_id
RETURNING *;

-- name: GetThumbnailAsset :one
SELECT * FROM thumbnail_assets
WHERE kind = sqlc.arg(kind) AND pack = sqlc.arg(pack) AND key = sqlc.arg(key);

-- name: ListThumbnailAssets :many
SELECT * FROM thumbnail_assets
WHERE kind = sqlc.arg(kind)
  AND (sqlc.arg(pack) = '' OR pack = sqlc.arg(pack))
ORDER BY pack, key;

-- name: DeleteThumbnailAsset :execrows
DELETE FROM thumbnail_assets
WHERE kind = sqlc.arg(kind) AND pack = sqlc.arg(pack) AND key = sqlc.arg(key);

-- name: DeleteThumbStyle :execrows
DELETE FROM thumb_styles WHERE owner_id = sqlc.arg(owner_id) AND key = sqlc.arg(key);

-- name: ThumbnailProjectLocked :one
SELECT (
    p.review_status <> ''
    OR p.upload_ready_revision IS NOT NULL
    OR COALESCE(p.youtube_video_id, '') <> ''
    OR EXISTS (
        SELECT 1 FROM calendar_items c
        WHERE c.project_id = p.id AND c.status <> 'failed'
    )
) AS locked
FROM stitch_projects p
WHERE p.id = sqlc.arg(id);

-- name: DeleteDraftThumbnail :one
WITH target AS (
    SELECT t.id, t.project_id
    FROM stitch_thumbnails t
    JOIN stitch_projects p ON p.id = t.project_id
    WHERE t.id = sqlc.arg(id)
      AND t.status IN ('draft', 'rendered')
      AND p.review_status = ''
      AND p.upload_ready_revision IS NULL
      AND COALESCE(p.youtube_video_id, '') = ''
      AND NOT EXISTS (
          SELECT 1 FROM calendar_items c
          WHERE c.project_id = p.id AND c.status <> 'failed'
      )
), cleared AS (
    UPDATE stitch_projects p
    SET thumbnail_id = NULL
    FROM target
    WHERE p.id = target.project_id AND p.thumbnail_id = target.id
    RETURNING p.id
), deleted AS (
    DELETE FROM stitch_thumbnails t
    USING target
    WHERE t.id = target.id
    RETURNING t.id, t.project_id
)
SELECT id, project_id FROM deleted;
