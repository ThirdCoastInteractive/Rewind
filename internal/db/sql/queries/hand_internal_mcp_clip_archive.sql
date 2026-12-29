-- Queries moved out of internal/mcp/clip_archive.go.
-- The SQL text matches the previous Go statement.

-- source: clipHitSQL
-- name: ClipHit :many
SELECT c.id::text, c.video_id::text, c.created_at, c.archived_at IS NOT NULL,
       EXISTS (
         SELECT 1 FROM stitch_projects p
         WHERE EXISTS (
             SELECT 1 FROM jsonb_array_elements(
                 CASE WHEN jsonb_typeof(p.document->'segments') = 'array' THEN p.document->'segments' ELSE '[]'::jsonb END
             ) seg
             WHERE seg->>'clip_id' = c.id::text
         )
         OR EXISTS (
             SELECT 1 FROM jsonb_array_elements(
                 CASE WHEN jsonb_typeof(p.segments) = 'array' THEN p.segments ELSE '[]'::jsonb END
             ) seg
             WHERE seg->>'clip_id' = c.id::text
         )
         OR EXISTS (
             SELECT 1 FROM jsonb_array_elements(
                 CASE WHEN jsonb_typeof(p.legacy_snapshot) = 'array' THEN p.legacy_snapshot
                      WHEN jsonb_typeof(p.legacy_snapshot->'segments') = 'array' THEN p.legacy_snapshot->'segments'
                      ELSE '[]'::jsonb END
             ) seg
             WHERE seg->>'clip_id' = c.id::text
         )
       )
FROM clips c
WHERE (sqlc.narg(ids)::uuid[] IS NULL OR c.id = ANY(sqlc.narg(ids)::uuid[]))
ORDER BY c.created_at, c.id;

-- source: statement
-- name: ClipArchiveRestore :exec
UPDATE clips
SET archived_at = NULL, updated_at = NOW()
WHERE id = ANY($1::uuid[]);

-- name: ClipArchiveSet :exec
UPDATE clips
SET archived_at = NOW(), updated_at = NOW()
WHERE id = ANY($1::uuid[]);
