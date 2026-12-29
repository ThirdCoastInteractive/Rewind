-- Queries moved out of internal/wiki/restore.go.
-- The SQL text matches the previous Go statement.

-- source: restorePageSQL
-- name: RestorePage :many
SELECT title, status, body, revision
FROM wiki_pages
WHERE tenant_id = $1 AND tree = $2 AND slug = $3;

-- source: restorePageLockSQL
-- name: RestorePageLock :many
SELECT title, status, body, revision
FROM wiki_pages
WHERE tenant_id = $1 AND tree = $2 AND slug = $3
FOR UPDATE;

-- source: restoreLastSummarySQL
-- name: RestoreLastSummary :one
SELECT summary
FROM wiki_revisions
WHERE tenant_id = $1 AND tree = $2 AND slug = $3
ORDER BY revision DESC
LIMIT 1;

-- source: restoreTombstoneSQL
-- name: RestoreTombstone :one
SELECT 1
FROM topic_tombstones
WHERE tenant_id = $1 AND (key = $2 OR slug = $2)
LIMIT 1;

-- source: restoreUpdateSQL
-- name: RestoreUpdate :execrows
UPDATE wiki_pages
SET status = $4
WHERE tenant_id = $1 AND tree = $2 AND slug = $3 AND status = 'archived';

-- source: restoreRevisionSQL
-- name: RestoreRevision :one
SELECT revision FROM wiki_pages
WHERE tenant_id = $1 AND tree = $2 AND slug = $3;
