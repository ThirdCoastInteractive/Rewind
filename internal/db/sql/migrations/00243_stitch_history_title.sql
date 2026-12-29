-- +goose Up
-- Undo and redo previously restored the document while leaving the library title stale.
UPDATE stitch_projects p
SET title = p.document->>'title'
FROM stitch_edits e
WHERE e.project_id = p.id AND e.revision = p.revision
  AND e.kind IN ('undo', 'redo') AND p.editor_enabled
  AND jsonb_typeof(p.document->'title') = 'string'
  AND e.after_document->>'title' = p.document->>'title'
  AND p.title IS DISTINCT FROM p.document->>'title';

-- +goose Down
SELECT 1;
