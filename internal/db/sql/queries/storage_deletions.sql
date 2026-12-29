-- name: ListStorageDeletionAudit :many
SELECT id, target_kind, target_id, actor, dry_run, force, bytes_freed, files, blockers, status, created_at, purged_at
FROM storage_deletions
ORDER BY created_at DESC
LIMIT sqlc.arg('page_limit') OFFSET sqlc.arg('page_offset');

-- name: FindDueStorageDeletions :many
SELECT d.id, d.target_kind, d.target_id, d.files
FROM storage_deletions d
WHERE d.status IN ('pending', 'retry', 'blocked') AND d.purged_at IS NULL
  AND ((d.target_kind = 'video' AND EXISTS (
    SELECT 1 FROM videos v WHERE v.id = d.target_id AND v.purge_after <= sqlc.arg('now')::timestamptz
  )) OR (d.target_kind = 'channel' AND EXISTS (
    SELECT 1 FROM channels c WHERE c.id = d.target_id AND c.purge_after <= sqlc.arg('now')::timestamptz
  )))
ORDER BY d.created_at
LIMIT sqlc.arg('page_limit');
