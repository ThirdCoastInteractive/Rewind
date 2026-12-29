-- Queries moved out of internal/poster/store.go.
-- The SQL text matches the previous Go statement.

-- source: inline:LoadProjectStyle
-- name: StoreLoadProjectStyle :one
SELECT COALESCE(text_style, 'null'::jsonb)
FROM stitch_projects
WHERE id = $1::uuid AND created_by = $2::uuid;

-- source: inline:LoadShowStyle
-- name: StoreLoadShowStyle :one
SELECT COALESCE(show_text_style, 'null'::jsonb)
FROM creators
WHERE id = $1::uuid;

-- source: inline:LoadPersonStyle
-- name: StoreLoadPersonStyle :one
SELECT COALESCE(text_style, 'null'::jsonb)
FROM people
WHERE id = $1::uuid AND merged_into IS NULL;

-- source: inline:FramePersonStyle
-- name: StoreFramePersonStyle :many
SELECT DISTINCT p.id::text
FROM face_observations f
JOIN face_index_sets s ON s.id = f.set_id
JOIN people p ON p.id = f.person_id
WHERE s.video_id = $1::uuid
  AND NOT f.dismissed
  AND p.merged_into IS NULL
  AND abs(f.sample_ts - $2) < 2
LIMIT 2;

-- source: inline:LoadVideoFile
-- name: StoreLoadVideoFile :one
SELECT COALESCE(video_path, ''), COALESCE(show_creator_id::text, '')
FROM videos
WHERE id = $1::uuid;

-- source: inline:LoadFaceBox
-- name: StoreLoadFaceBox :one
SELECT f.box, f.width, f.height
FROM face_observations f
JOIN face_index_sets s ON s.id = f.set_id
WHERE s.video_id = $1::uuid
  AND f.person_id = $2::uuid
  AND NOT f.dismissed
ORDER BY abs(f.sample_ts - $3)
LIMIT 1;

-- source: inline:LoadFacesNear
-- name: StoreLoadFacesNear :many
SELECT f.box, f.width, f.height, f.score, f.sample_ts
FROM face_observations f
JOIN face_index_sets s ON s.id = f.set_id
WHERE s.video_id = $1::uuid
  AND s.active
  AND s.status = 'succeeded'
  AND NOT f.dismissed
  AND f.sample_ts = (
    SELECT o.sample_ts
    FROM face_observations o
    JOIN face_index_sets i ON i.id = o.set_id
    WHERE i.video_id = $1::uuid
      AND i.active
      AND i.status = 'succeeded'
      AND NOT o.dismissed
      AND abs(o.sample_ts - $2::float8) < 2.5
    ORDER BY abs(o.sample_ts - $2::float8), o.sample_ts
    LIMIT 1
  )
ORDER BY f.score DESC, f.face_index;

-- source: inline:SetThumbnailPath
-- name: StoreSetThumbnailPath :execrows
UPDATE stitch_projects
SET thumbnail_path = $2, updated_at = now()
WHERE id = $1::uuid AND created_by = $3::uuid;
