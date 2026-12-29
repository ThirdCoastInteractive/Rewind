-- name: GetStitchSourceLayout :one
SELECT video_id, layout, confident, face_verified, updated_at
FROM stitch_source_layouts
WHERE video_id = sqlc.arg(video_id);

-- name: UpsertStitchSourceLayout :exec
INSERT INTO stitch_source_layouts (video_id, layout, confident, face_verified)
VALUES (sqlc.arg(video_id), sqlc.arg(layout)::jsonb, sqlc.arg(confident), sqlc.arg(face_verified))
ON CONFLICT (video_id) DO UPDATE SET
    layout = EXCLUDED.layout,
    confident = EXCLUDED.confident,
    face_verified = EXCLUDED.face_verified,
    updated_at = now();

-- name: ClearStitchSourceLayout :execrows
DELETE FROM stitch_source_layouts
WHERE video_id = sqlc.arg(video_id);
