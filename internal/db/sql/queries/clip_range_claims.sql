-- Lock the same source as create_clip before checking or inserting claims.
-- name: PruneExpiredRangeClaims :exec
DELETE FROM clip_range_claims WHERE video_id=sqlc.arg(video_id) AND expires_at <= clock_timestamp();

-- name: GetOverlappingRangeClaim :one
SELECT * FROM clip_range_claims
WHERE video_id=sqlc.arg(video_id)
  AND expires_at > clock_timestamp()
  AND start_seconds < sqlc.arg(range_end)::float8
  AND end_seconds > sqlc.arg(range_start)::float8
  AND id IS DISTINCT FROM sqlc.narg(except_id)::uuid
ORDER BY start_seconds, id LIMIT 1;

-- name: InsertRangeClaim :one
INSERT INTO clip_range_claims(video_id,start_seconds,end_seconds,owner,user_id,token_id,expires_at)
VALUES(sqlc.arg(video_id),sqlc.arg(start_seconds),sqlc.arg(end_seconds),sqlc.arg(owner),
    sqlc.arg(user_id),sqlc.arg(token_id),clock_timestamp()+sqlc.arg(ttl_seconds)::int*interval '1 second')
RETURNING *;

-- name: GetActiveRangeClaim :one
SELECT * FROM clip_range_claims WHERE id=sqlc.arg(id) AND video_id=sqlc.arg(video_id)
AND token_id=sqlc.arg(token_id) AND user_id=sqlc.arg(user_id) AND expires_at > clock_timestamp();

-- name: SetStitchProjectAgent :exec
UPDATE stitch_projects SET created_by_agent=sqlc.arg(created_by_agent) WHERE id=sqlc.arg(id);
