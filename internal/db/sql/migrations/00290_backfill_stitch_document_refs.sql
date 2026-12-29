-- +goose Up
-- Commit the triggers before reading historical rows so edits can continue
-- during backfill. Never overwrite a more recent version written by a trigger.
INSERT INTO stitch_job_document_refs(job_id, ids)
SELECT j.id, stitch_document_ids(concat(j.document_snapshot::text, j.segments::text))
FROM stitch_jobs j
WHERE NOT EXISTS (SELECT 1 FROM stitch_job_document_refs r WHERE r.job_id = j.id)
FOR KEY SHARE OF j
ON CONFLICT (job_id) DO NOTHING;

INSERT INTO stitch_project_document_refs(project_id, ids)
SELECT p.id, stitch_document_ids(concat(p.document::text, p.segments::text,
    p.undo_stack::text, p.redo_stack::text, p.legacy_snapshot::text))
FROM stitch_projects p
WHERE NOT EXISTS (SELECT 1 FROM stitch_project_document_refs r WHERE r.project_id = p.id)
FOR KEY SHARE OF p
ON CONFLICT (project_id) DO NOTHING;

ANALYZE stitch_job_document_refs;
ANALYZE stitch_project_document_refs;

-- +goose Down
-- Derived rows belong to the triggers in 289. Keep them until those are dropped.
SELECT 1;
