-- Queries moved out of internal/stitch/caption_preview_cache.go.
-- The SQL text matches the previous Go statement.

-- source: inline:CaptionFrameSourceFingerprint
-- name: CaptionPreviewCacheCaptionFrameSourceFingerprint :many
SELECT id::text,video_id::text FROM clips WHERE id IN (
  SELECT CASE WHEN value ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN value::uuid END
  FROM unnest($1::text[]) AS inputs(value)
);

-- source: inline:CaptionFrameSourceFingerprint
-- name: CaptionPreviewCacheCaptionFrameSourceFingerprint2 :many
SELECT id::text,coalesce(file_hash,''),coalesce(file_size,0)::text,updated_at::text FROM videos WHERE id IN (
  SELECT CASE WHEN value ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN value::uuid END
  FROM unnest($1::text[]) AS inputs(value)
);

-- source: inline:CaptionFrameSourceFingerprint
-- name: CaptionPreviewCacheCaptionFrameSourceFingerprint3 :many
SELECT id::text,file_path,coalesce(size_bytes,0)::text,updated_at::text FROM stitch_jobs WHERE id IN (
  SELECT CASE WHEN value ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN value::uuid END
  FROM unnest($1::text[]) AS inputs(value)
);
