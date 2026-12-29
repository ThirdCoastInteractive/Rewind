-- Cold media is a local file whose last activity is at or before the cutoff.
-- Last activity is the newest playback time, or created_at when nobody has played it.
-- Protected videos, and videos on a protected channel, are kept.
-- file_size is the source file. Rows with no size are not listed.

-- CountColdMedia counts cold local files and how many of those are protected.
-- name: CountColdMedia :one
SELECT
    COUNT(*) FILTER (WHERE NOT kept)::bigint AS eligible,
    COUNT(*) FILTER (WHERE kept)::bigint AS kept,
    COALESCE(SUM(file_size) FILTER (WHERE NOT kept), 0)::bigint AS eligible_bytes
FROM (
    SELECT
        v.file_size,
        (
            v.protected
            OR EXISTS (
                SELECT 1
                FROM channels c
                WHERE c.protected
                  AND (
                      c.id = v.channel_row_id
                      OR (btrim(c.uploader) <> '' AND btrim(v.uploader) <> '' AND c.uploader = v.uploader)
                  )
            )
        ) AS kept
    FROM videos v
    WHERE (sqlc.narg('tenant_id')::uuid IS NULL OR v.tenant_id = sqlc.narg('tenant_id'))
      AND v.deleted_at IS NULL
      AND v.media = 'file'
      AND v.video_path IS NOT NULL
      AND btrim(v.video_path) <> ''
      AND v.file_size IS NOT NULL
      AND v.file_size >= sqlc.arg('min_bytes')::bigint
      AND COALESCE(
            (SELECT MAX(p.updated_at) FROM playback_positions p WHERE p.video_id = v.id),
            v.created_at
          ) <= sqlc.arg('cutoff')::timestamptz
) cold;

-- ListColdMedia is the first page of cold files, largest source first.
-- Protected videos are absent.
-- name: ListColdMedia :many
SELECT
    v.id,
    v.title,
    v.uploader,
    v.file_size,
    v.created_at,
    (
        SELECT MAX(p.updated_at)
        FROM playback_positions p
        WHERE p.video_id = v.id
    )::timestamptz AS last_played,
    (SELECT COUNT(*) FROM clips cl WHERE cl.video_id = v.id)::bigint AS clip_count
FROM videos v
WHERE (sqlc.narg('tenant_id')::uuid IS NULL OR v.tenant_id = sqlc.narg('tenant_id'))
  AND v.deleted_at IS NULL
  AND v.media = 'file'
  AND v.video_path IS NOT NULL
  AND btrim(v.video_path) <> ''
  AND v.file_size IS NOT NULL
  AND v.file_size >= sqlc.arg('min_bytes')::bigint
  AND COALESCE(
        (SELECT MAX(p.updated_at) FROM playback_positions p WHERE p.video_id = v.id),
        v.created_at
      ) <= sqlc.arg('cutoff')::timestamptz
  AND NOT v.protected
  AND NOT EXISTS (
      SELECT 1
      FROM channels c
      WHERE c.protected
        AND (
            c.id = v.channel_row_id
            OR (btrim(c.uploader) <> '' AND btrim(v.uploader) <> '' AND c.uploader = v.uploader)
        )
  )
ORDER BY v.file_size DESC, v.id ASC
LIMIT sqlc.arg('page_limit');

-- ListColdMediaIDs is the full eligible set for a release.
-- The release loop checks protection again.
-- name: ListColdMediaIDs :many
SELECT v.id
FROM videos v
WHERE (sqlc.narg('tenant_id')::uuid IS NULL OR v.tenant_id = sqlc.narg('tenant_id'))
  AND v.deleted_at IS NULL
  AND v.media = 'file'
  AND v.video_path IS NOT NULL
  AND btrim(v.video_path) <> ''
  AND v.file_size IS NOT NULL
  AND v.file_size >= sqlc.arg('min_bytes')::bigint
  AND COALESCE(
        (SELECT MAX(p.updated_at) FROM playback_positions p WHERE p.video_id = v.id),
        v.created_at
      ) <= sqlc.arg('cutoff')::timestamptz
  AND NOT v.protected
  AND NOT EXISTS (
      SELECT 1
      FROM channels c
      WHERE c.protected
        AND (
            c.id = v.channel_row_id
            OR (btrim(c.uploader) <> '' AND btrim(v.uploader) <> '' AND c.uploader = v.uploader)
        )
  )
ORDER BY v.file_size DESC, v.id ASC;

-- ReleaseVideoMedia drops the file columns and keeps the library row.
-- A row that is already metadata is left alone.
-- name: ReleaseVideoMedia :exec
UPDATE videos
SET media = 'metadata',
    video_path = NULL,
    thumbnail_path = NULL,
    file_hash = NULL,
    file_size = NULL,
    assets_status = '{}'::asset_status_map,
    updated_at = NOW()
WHERE id = sqlc.arg('id')
  AND media = 'file';

-- GetVideoDeleteFacts reads the row a delete dialog classifies.
-- name: GetVideoDeleteFacts :one
SELECT v.title,
       COALESCE(v.video_path, '')::text AS video_path,
       COALESCE(v.thumbnail_path, '')::text AS thumbnail_path,
       COALESCE(v.file_size, 0)::bigint AS file_size,
       v.media::text AS media,
       v.protected,
       v.deleted_at,
       v.purge_after,
       v.storage_purge_claimed_at,
       COALESCE((
           SELECT bool_or(c.protected) FROM channels c
           WHERE c.id = v.channel_row_id
              OR (btrim(c.uploader) <> '' AND btrim(v.uploader) <> '' AND c.uploader = v.uploader)
       ), false)::boolean AS channel_protected,
       COALESCE((
           SELECT d.cleanup_kind FROM storage_deletions d
           WHERE d.target_kind = 'video' AND d.target_id = v.id AND d.purged_at IS NULL
           ORDER BY d.created_at DESC LIMIT 1
       ), '')::text AS cleanup_kind,
       COALESCE((SELECT count(*) FROM clips cl WHERE cl.video_id = v.id), 0)::bigint AS clip_count,
       COALESCE((SELECT count(*) FROM markers m WHERE m.video_id = v.id), 0)::bigint AS marker_count,
       v.archived_by
FROM videos v WHERE v.id = sqlc.arg(id);

-- ListStorageCandidates lists videos that still have a source, a thumbnail, a
-- non-metadata file, or an earlier deletion mark. Generated size is measured
-- from the video directory by the caller.
-- name: ListStorageCandidates :many
SELECT v.id,
       v.title,
       COALESCE(v.uploader, '')::text AS uploader,
       COALESCE(v.video_path, '')::text AS video_path,
       COALESCE(v.file_size, 0)::bigint AS file_size,
       v.protected,
       COALESCE((
           SELECT bool_or(c.protected) FROM channels c
           WHERE c.id = v.channel_row_id
              OR (btrim(c.uploader) <> '' AND btrim(v.uploader) <> '' AND c.uploader = v.uploader)
       ), false)::boolean AS channel_protected,
       v.deleted_at,
       COALESCE((
           SELECT d.cleanup_kind FROM storage_deletions d
           WHERE d.target_kind = 'video' AND d.target_id = v.id AND d.purged_at IS NULL AND d.status IN ('pending','retry','blocked','purging','preparing')
           ORDER BY d.created_at DESC LIMIT 1
       ), '')::text AS cleanup_kind,
       COALESCE((
           SELECT d.status FROM storage_deletions d
           WHERE d.target_kind = 'video' AND d.target_id = v.id AND d.purged_at IS NULL AND d.status IN ('pending','retry','blocked','purging','preparing')
           ORDER BY d.created_at DESC LIMIT 1
       ), '')::text AS cleanup_status,
       COALESCE((SELECT count(*) FROM clips cl WHERE cl.video_id = v.id AND cl.archived_at IS NULL), 0)::bigint AS clip_count,
       (SELECT max(pp.updated_at) FROM playback_positions pp WHERE pp.video_id = v.id)::timestamptz AS last_played
FROM videos v
WHERE (sqlc.narg(channel_id)::uuid IS NULL OR v.channel_row_id = sqlc.narg(channel_id))
  AND (
      sqlc.narg(idle_before)::timestamptz IS NULL
      OR COALESCE((SELECT max(pp.updated_at) FROM playback_positions pp WHERE pp.video_id = v.id), '-infinity'::timestamptz) <= sqlc.narg(idle_before)
  )
  AND (sqlc.narg(min_source_bytes)::bigint IS NULL OR COALESCE(v.file_size, 0) >= sqlc.narg(min_source_bytes))
  AND (
      sqlc.narg(created_before)::timestamptz IS NULL
      OR (sqlc.arg(age_basis)::text = 'upload_date' AND v.upload_date IS NOT NULL AND v.upload_date <= sqlc.narg(created_before)::date)
      OR (sqlc.arg(age_basis)::text <> 'upload_date' AND v.created_at <= sqlc.narg(created_before))
  )
  AND (
      COALESCE(v.file_size, 0) > 0
      OR NULLIF(btrim(COALESCE(v.video_path, '')), '') IS NOT NULL
      OR NULLIF(btrim(COALESCE(v.thumbnail_path, '')), '') IS NOT NULL
      OR v.media::text <> 'metadata'
      OR v.deleted_at IS NOT NULL
  )
ORDER BY COALESCE(v.file_size, 0) DESC, v.id
LIMIT sqlc.arg(limit_n) OFFSET sqlc.arg(offset_n);

-- StorageExistingVideos returns the ids from the set that still have a library row.
-- name: StorageExistingVideos :many
SELECT id FROM videos WHERE id = ANY(sqlc.arg(ids)::uuid[]);

-- ListStorageChannelOptions lists channels for the storage filter.
-- name: ListStorageChannelOptions :many
SELECT c.id, COALESCE(NULLIF(btrim(c.uploader), ''), c.id::text)::text AS name
FROM channels c
WHERE c.deleted_at IS NULL
ORDER BY name, c.id
LIMIT 500;

-- StorageChannelVideoIDs lists every video row on one channel.
-- name: StorageChannelVideoIDs :many
SELECT id FROM videos WHERE channel_row_id = sqlc.arg(channel_id);
