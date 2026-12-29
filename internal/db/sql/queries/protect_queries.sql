-- SetVideoProtected marks or clears one video. A selected delete still removes it.
-- name: SetVideoProtected :exec
UPDATE videos
SET protected = sqlc.arg(protected),
    updated_at = NOW()
WHERE id = sqlc.arg(id);

-- SetChannelsProtectedByUploader marks every channel row for this uploader.
-- An empty uploader matches nothing.
-- name: SetChannelsProtectedByUploader :execrows
UPDATE channels
SET protected = sqlc.arg(protected),
    updated_at = NOW()
WHERE uploader = sqlc.arg(uploader)
  AND btrim(uploader) <> '';

-- ChannelProtectionByUploader is the channel page flag: any protected row counts.
-- name: ChannelProtectionByUploader :one
SELECT
    COUNT(*)::bigint AS channel_count,
    COALESCE(bool_or(protected), false)::boolean AS protected
FROM channels
WHERE uploader = sqlc.arg(uploader)
  AND btrim(uploader) <> '';

-- GetVideoProtection reports the video flag and whether a protected channel covers it.
-- name: GetVideoProtection :one
SELECT
    v.protected AS video_protected,
    COALESCE((
        SELECT bool_or(c.protected)
        FROM channels c
        WHERE c.protected
          AND (
              c.id = v.channel_row_id
              OR (btrim(c.uploader) <> '' AND btrim(v.uploader) <> '' AND c.uploader = v.uploader)
          )
    ), false)::boolean AS channel_protected
FROM videos v
WHERE v.id = sqlc.arg(id);

-- CountVideosForPurge counts rows at least as old as the cutoff.
-- Protected videos, and videos on a protected channel, are kept.
-- A null upload date is never eligible on the uploaded basis.
-- name: CountVideosForPurge :one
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
      AND (
          (sqlc.arg('basis')::text = 'archived' AND v.created_at <= sqlc.arg('archived_before')::timestamptz)
          OR (
              sqlc.arg('basis')::text = 'uploaded'
              AND v.upload_date IS NOT NULL
              AND v.upload_date <= sqlc.arg('uploaded_before')::date
          )
      )
) aged;

-- ListVideoIDsForPurge is the server-side match set for an age purge.
-- name: ListVideoIDsForPurge :many
SELECT v.id
FROM videos v
WHERE (sqlc.narg('tenant_id')::uuid IS NULL OR v.tenant_id = sqlc.narg('tenant_id'))
  AND (
      (sqlc.arg('basis')::text = 'archived' AND v.created_at <= sqlc.arg('archived_before')::timestamptz)
      OR (
          sqlc.arg('basis')::text = 'uploaded'
          AND v.upload_date IS NOT NULL
          AND v.upload_date <= sqlc.arg('uploaded_before')::date
      )
  )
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
ORDER BY v.created_at ASC, v.id ASC;
