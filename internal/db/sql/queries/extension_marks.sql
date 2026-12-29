-- Extension mark rows form an idempotency key for a user, video, and rounded millisecond range.
-- The caller runs these statements and clip creation inside one transaction.
-- name: InsertExtensionMark :exec
INSERT INTO extension_marks(user_id, video_id, start_ms, end_ms)
VALUES (sqlc.arg(user_id), sqlc.arg(video_id), sqlc.arg(start_ms), sqlc.arg(end_ms))
ON CONFLICT (user_id, video_id, start_ms, end_ms) DO NOTHING;

-- name: GetExtensionMarkForUpdate :one
SELECT clip_id FROM extension_marks
WHERE user_id = sqlc.arg(user_id) AND video_id = sqlc.arg(video_id)
  AND start_ms = sqlc.arg(start_ms) AND end_ms = sqlc.arg(end_ms)
FOR UPDATE;

-- name: SetExtensionMarkClip :exec
UPDATE extension_marks SET clip_id = sqlc.arg(clip_id)
WHERE user_id = sqlc.arg(user_id) AND video_id = sqlc.arg(video_id)
  AND start_ms = sqlc.arg(start_ms) AND end_ms = sqlc.arg(end_ms);
