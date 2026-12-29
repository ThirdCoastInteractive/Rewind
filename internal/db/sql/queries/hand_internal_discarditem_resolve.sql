-- Queries moved out of internal/discarditem/resolve.go.
-- The SQL text matches the previous Go statement.

-- source: inline:ResolveStoredTx
-- name: ResolveResolveStoredTx :one
SELECT id FROM clips WHERE id=$1 FOR UPDATE;

-- source: inline:ResolveStoredTx
-- name: ResolveResolveStoredTx2 :one
SELECT document FROM stitch_projects WHERE id=$1 AND created_by=$2 FOR UPDATE;

-- source: inline:ResolveStoredTx
-- name: ResolveResolveStoredTx3 :one
SELECT id FROM clips WHERE id=$1 FOR UPDATE;

-- source: inline:projectRanges
-- name: ResolveProjectRanges :one
SELECT id FROM clips WHERE id=$1 FOR UPDATE;

-- source: inline:SourceIDs
-- name: ResolveSourceIDs :many
SELECT video_id FROM clips WHERE id=ANY($1::uuid[]);
