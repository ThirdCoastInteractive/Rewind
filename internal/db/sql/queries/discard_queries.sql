-- name: InsertDiscard :one
INSERT INTO discards (item_type, item_identity, source_video_id, start_us, end_us, layout_identity, reason, owner_id, author_id, author_name, author_kind)
VALUES (sqlc.arg(item_type), sqlc.arg(item_identity), sqlc.arg(source_video_id), sqlc.arg(start_us), sqlc.arg(end_us), sqlc.arg(layout_identity), sqlc.arg(reason), sqlc.arg(owner_id), sqlc.arg(author_id), sqlc.arg(author_name), sqlc.arg(author_kind))
RETURNING id, item_type, item_identity, source_video_id, start_us, end_us, layout_identity, reason, author_id, author_name, author_kind, created_at, restored_at, restored_by;

-- name: LockDiscardSource :exec
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(source_video_id)::text, 0));

-- name: FindActiveDiscard :one
SELECT id, item_type, item_identity, source_video_id, start_us, end_us, layout_identity, reason, owner_id, author_id, author_name, author_kind, created_at
FROM discards
WHERE restored_at IS NULL AND owner_id = sqlc.arg(owner_id) AND source_video_id = sqlc.arg(source_video_id)
  AND ((item_type <> 'layout' AND end_us > start_us AND sqlc.arg(proposed_end_us)::bigint > sqlc.arg(proposed_start_us)::bigint
        AND start_us < sqlc.arg(proposed_end_us)::bigint AND end_us > sqlc.arg(proposed_start_us)::bigint)
       OR (item_type = 'layout' AND sqlc.arg(layout_identity)::text <> '' AND layout_identity = sqlc.arg(layout_identity)))
ORDER BY created_at DESC LIMIT 1;

-- name: ListDiscardsForSource :many
SELECT id, item_type, item_identity, source_video_id, start_us, end_us, layout_identity, reason, owner_id, author_id, author_name, author_kind, created_at, restored_at, restored_by
FROM discards WHERE owner_id = sqlc.arg(owner_id) AND source_video_id = sqlc.arg(source_video_id) ORDER BY created_at DESC;

-- name: GetDiscard :one
SELECT id, item_type, item_identity, source_video_id, start_us, end_us, layout_identity, reason, owner_id, author_id, author_name, author_kind, created_at, restored_at, restored_by
FROM discards WHERE owner_id = sqlc.arg(owner_id) AND id = sqlc.arg(id);

-- name: ListDiscardsForSources :many
SELECT id, item_type, item_identity, source_video_id, start_us, end_us, layout_identity, reason, owner_id, author_id, author_name, author_kind, created_at, restored_at, restored_by
FROM discards WHERE owner_id = sqlc.arg(owner_id) AND source_video_id = ANY(sqlc.arg(source_video_ids)::uuid[]) ORDER BY created_at DESC;

-- name: RestoreDiscard :execrows
UPDATE discards SET restored_at = now(), restored_by = sqlc.arg(restored_by)
WHERE id = sqlc.arg(id) AND owner_id = sqlc.arg(owner_id) AND restored_at IS NULL;
