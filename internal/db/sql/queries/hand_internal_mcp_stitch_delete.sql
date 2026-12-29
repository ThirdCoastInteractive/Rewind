-- Queries moved out of internal/mcp/stitch_delete.go.
-- The SQL text matches the previous Go statement.

-- source: clipReferencesInStitchSQL
-- A parameter in the same predicate as the jsonb element alias makes sqlc
-- drop that alias. The needle row keeps the text comparison.
-- name: ClipReferencesInStitch :one
SELECT EXISTS (
  SELECT 1
  FROM (SELECT sqlc.arg(clip_id)::text AS clip_id) needle
  JOIN stitch_projects p ON true
  WHERE EXISTS (
    SELECT 1 FROM jsonb_array_elements(
      CASE WHEN jsonb_typeof(p.document->'segments') = 'array' THEN p.document->'segments' ELSE '[]'::jsonb END
    ) seg
    WHERE seg->>'clip_id' = needle.clip_id
  ) OR EXISTS (
    SELECT 1 FROM jsonb_array_elements(
      CASE WHEN jsonb_typeof(p.segments) = 'array' THEN p.segments ELSE '[]'::jsonb END
    ) seg
    WHERE seg->>'clip_id' = needle.clip_id
  ) OR EXISTS (
    SELECT 1 FROM jsonb_array_elements(
      CASE WHEN jsonb_typeof(p.legacy_snapshot) = 'array' THEN p.legacy_snapshot
           WHEN jsonb_typeof(p.legacy_snapshot->'segments') = 'array' THEN p.legacy_snapshot->'segments'
           ELSE '[]'::jsonb END
    ) seg
    WHERE seg->>'clip_id' = needle.clip_id
  )
);

-- source: inline:deleteClipsMCP
-- name: StitchDeleteDeleteClipsMCP :exec
DELETE FROM clips WHERE id=ANY($1::uuid[]) AND created_by=$2;

-- source: inline:deleteStitchProjectAndOrphans
-- name: StitchDeleteDeleteStitchProjectAndOrphans :one
SELECT document, segments, legacy_snapshot, review_status FROM stitch_projects WHERE id=$1 AND created_by=$2 FOR UPDATE;

-- source: inline:deleteStitchProjectAndOrphans
-- name: StitchDeleteDeleteStitchProjectAndOrphans2 :execrows
DELETE FROM stitch_projects WHERE id=$1 AND created_by=$2;

-- source: inline:deleteStitchProjectAndOrphans
-- name: StitchDeleteDeleteStitchProjectAndOrphans3 :exec
DELETE FROM clips WHERE id=ANY($1::uuid[]) AND created_by=$2;

-- source: inline:ownedClipIDs
-- name: StitchDeleteOwnedClipIDs :many
SELECT id::text FROM clips WHERE id=ANY($1::uuid[]) AND created_by=$2 ORDER BY id FOR UPDATE;
