-- +goose Up
-- Index UUIDs wherever they occur, including free text and legacy documents.
-- Keep them off the render queue rows so progress updates never parse snapshots.
-- +goose StatementBegin
CREATE FUNCTION stitch_document_ids(body text) RETURNS uuid[]
LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
    SELECT ARRAY(
        SELECT DISTINCT m[1]::uuid
        FROM regexp_matches(body, '[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}', 'gi') m
        ORDER BY 1
    );
$$;
-- +goose StatementEnd

CREATE TABLE stitch_job_document_refs (
    job_id uuid PRIMARY KEY REFERENCES stitch_jobs(id) ON DELETE CASCADE,
    ids uuid[] NOT NULL
);
CREATE TABLE stitch_project_document_refs (
    project_id uuid PRIMARY KEY REFERENCES stitch_projects(id) ON DELETE CASCADE,
    ids uuid[] NOT NULL
);
CREATE INDEX stitch_job_document_ids_idx ON stitch_job_document_refs USING gin(ids);
CREATE INDEX stitch_project_document_ids_idx ON stitch_project_document_refs USING gin(ids);

-- +goose StatementBegin
CREATE FUNCTION sync_stitch_document_refs() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_TABLE_NAME = 'stitch_jobs' THEN
        INSERT INTO stitch_job_document_refs(job_id, ids)
        VALUES (NEW.id, stitch_document_ids(concat(NEW.document_snapshot::text, NEW.segments::text)))
        ON CONFLICT (job_id) DO UPDATE SET ids = excluded.ids
        WHERE stitch_job_document_refs.ids <> excluded.ids;
    ELSE
        INSERT INTO stitch_project_document_refs(project_id, ids)
        VALUES (NEW.id, stitch_document_ids(concat(NEW.document::text, NEW.segments::text,
            NEW.undo_stack::text, NEW.redo_stack::text, NEW.legacy_snapshot::text)))
        ON CONFLICT (project_id) DO UPDATE SET ids = excluded.ids
        WHERE stitch_project_document_refs.ids <> excluded.ids;
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER sync_stitch_job_document_refs
AFTER INSERT OR UPDATE OF document_snapshot, segments ON stitch_jobs
FOR EACH ROW EXECUTE FUNCTION sync_stitch_document_refs();
CREATE TRIGGER sync_stitch_project_document_refs
AFTER INSERT OR UPDATE OF document, segments, undo_stack, redo_stack, legacy_snapshot ON stitch_projects
FOR EACH ROW EXECUTE FUNCTION sync_stitch_document_refs();

-- +goose Down
DROP TRIGGER sync_stitch_project_document_refs ON stitch_projects;
DROP TRIGGER sync_stitch_job_document_refs ON stitch_jobs;
DROP FUNCTION sync_stitch_document_refs();
DROP TABLE stitch_project_document_refs, stitch_job_document_refs;
DROP FUNCTION stitch_document_ids(text);
