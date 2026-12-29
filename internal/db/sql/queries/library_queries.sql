-- name: InsertLibraryAsset :one
INSERT INTO library_assets (kind, title, tags, collection, show_key, owner_id, favorite)
VALUES (
    sqlc.arg(kind), sqlc.arg(title), sqlc.arg(tags)::text[], sqlc.arg(collection),
    sqlc.arg(show_key), sqlc.arg(owner_id), sqlc.arg(favorite)
)
RETURNING *;

-- name: InsertLibraryVersion :one
INSERT INTO library_asset_versions (
    asset_id, version, path, mime, width, height, bytes, sha256, has_alpha, source,
    model_id, prompt, negative, seed, settings, original_version_id, license, created_by
)
VALUES (
    sqlc.arg(asset_id), sqlc.arg(version), sqlc.arg(path), sqlc.arg(mime),
    sqlc.arg(width), sqlc.arg(height), sqlc.arg(bytes), sqlc.arg(sha256), sqlc.arg(has_alpha),
    sqlc.arg(source), sqlc.arg(model_id), sqlc.arg(prompt), sqlc.arg(negative), sqlc.arg(seed),
    sqlc.arg(settings)::jsonb, sqlc.arg(original_version_id), sqlc.arg(license), sqlc.arg(created_by)
)
ON CONFLICT (sha256) DO NOTHING
RETURNING *;

-- name: GetLibraryVersionByHash :one
SELECT * FROM library_asset_versions WHERE sha256 = sqlc.arg(sha256);

-- name: GetLibraryVersion :one
SELECT * FROM library_asset_versions WHERE id = sqlc.arg(id);

-- name: GetLibraryAsset :one
SELECT * FROM library_assets WHERE id = sqlc.arg(id);

-- name: NextLibraryVersion :one
SELECT (COALESCE(MAX(version), 0) + 1)::integer AS version
FROM library_asset_versions
WHERE asset_id = sqlc.arg(asset_id);

-- name: SetLibraryHead :exec
UPDATE library_assets
SET head_version_id = sqlc.arg(head_version_id), updated_at = now()
WHERE id = sqlc.arg(id);

-- name: LibraryStoredBytes :one
SELECT COALESCE(SUM(bytes), 0)::bigint AS bytes FROM library_asset_versions;

-- name: GetRuntimeSetting :one
SELECT value FROM runtime_settings WHERE key = sqlc.arg(key);

-- name: SearchLibraryAssets :many
SELECT a.id, a.kind, a.title, a.tags, a.show_key, a.favorite, a.head_version_id,
       v.width, v.height, v.bytes, v.has_alpha, v.model_id, v.seed, v.sha256
FROM library_assets AS a
JOIN library_asset_versions AS v ON v.id = a.head_version_id
WHERE a.archived_at IS NULL
  AND (sqlc.arg(kind)::text = '' OR a.kind = sqlc.arg(kind)::text)
  AND (sqlc.arg(show_key)::text = '' OR a.show_key = sqlc.arg(show_key)::text)
  AND (
      sqlc.narg(owner_id)::uuid IS NULL
      OR a.owner_id = sqlc.narg(owner_id)::uuid
      OR a.owner_id IS NULL
  )
  AND (
      sqlc.arg(query)::text = ''
      OR a.title ILIKE '%' || sqlc.arg(query)::text || '%'
      OR EXISTS (
          SELECT 1 FROM unnest(a.tags) AS tag
          WHERE tag ILIKE '%' || sqlc.arg(query)::text || '%'
      )
  )
ORDER BY a.updated_at DESC
LIMIT 60;

-- name: InsertLibraryUpload :one
INSERT INTO library_uploads (owner_id, expires_at, state)
VALUES (sqlc.arg(owner_id), sqlc.arg(expires_at), 'open')
RETURNING *;

-- name: GetLibraryUpload :one
SELECT * FROM library_uploads WHERE id = sqlc.arg(id);

-- name: FinishLibraryUpload :one
UPDATE library_uploads
SET state = 'complete',
    size = sqlc.arg(size),
    mime = sqlc.arg(mime),
    sha256 = sqlc.arg(sha256),
    version_id = sqlc.arg(version_id),
    path = sqlc.arg(path)
WHERE id = sqlc.arg(id) AND state = 'open' AND expires_at > now()
RETURNING *;

-- name: ExpireLibraryUpload :exec
UPDATE library_uploads SET state = 'expired' WHERE id = sqlc.arg(id) AND state = 'open';

-- name: LibraryVersionReferenced :one
SELECT EXISTS (
    SELECT 1 FROM stitch_thumbnails
    WHERE position(sqlc.arg(version_id)::text IN spec::text) > 0
) AS referenced;

-- name: ArchiveLibraryAsset :exec
UPDATE library_assets
SET archived_at = now(), updated_at = now()
WHERE id = sqlc.arg(id) AND archived_at IS NULL;

-- name: DeleteLibraryVersion :exec
DELETE FROM library_asset_versions WHERE id = sqlc.arg(id);

-- name: GetImageGenByIdentity :one
SELECT * FROM ml_jobs
WHERE kind = 'image_gen'
  AND model_digest = sqlc.arg(model_digest)
  AND prompt_version = sqlc.arg(prompt_version)
  AND input_hash = sqlc.arg(input_hash)
  AND video_id IS NOT DISTINCT FROM sqlc.narg(video_id)::uuid
ORDER BY created_at
LIMIT 1;

-- SetMLJobCheckpointIfEmpty stores the image_gen request on a queued row.
-- A progress update owns the checkpoint after claim. This does not replace one.
-- name: SetMLJobCheckpointIfEmpty :exec
UPDATE ml_jobs
SET checkpoint = sqlc.arg(checkpoint), updated_at = now()
WHERE id = sqlc.arg(id)
  AND status = 'queued'
  AND (checkpoint IS NULL OR checkpoint = '{}'::jsonb);

-- LatestImageGenJob is the newest plate or clipart job for one project.
-- name: LatestImageGenJob :one
SELECT * FROM ml_jobs
WHERE kind = 'image_gen'
  AND checkpoint->>'project_id' = sqlc.arg(project_id)::text
ORDER BY created_at DESC
LIMIT 1;
