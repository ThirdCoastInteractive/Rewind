-- +goose Up
-- The exports page was parsing document_snapshot for every stitch job on each
-- load and again on every live tick. These columns keep the queue sort and the
-- orientation label so that read does not touch the snapshot.

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION stitch_export_orientation(
    document_snapshot jsonb,
    render_options jsonb,
    project_document jsonb
) RETURNS text
LANGUAGE sql
STABLE
AS $$
SELECT CASE
    WHEN dims.aspect IN ('9:16', '9/16') OR (dims.w > 0 AND dims.h > 0 AND abs((dims.h / NULLIF(dims.w, 0)) - (16.0 / 9.0)) <= 0.05) THEN '9:16'
    WHEN dims.h > dims.w OR (dims.w = 0 AND dims.h = 0 AND dims.aspect IN ('9:16', '9/16')) THEN 'portrait'
    WHEN dims.w > 0 AND dims.h > 0 AND dims.w >= dims.h THEN 'landscape'
    ELSE COALESCE(render_options->>'orientation', document_snapshot->>'orientation', '')
END
FROM (
    SELECT
        CASE
            WHEN COALESCE(document_snapshot->'document'->>'width', document_snapshot->>'width', '') ~ '^[0-9]+(\.[0-9]+)?$' THEN COALESCE(document_snapshot->'document'->>'width', document_snapshot->>'width')::float8
            WHEN COALESCE(project_document->>'width', '') ~ '^[0-9]+(\.[0-9]+)?$' THEN (project_document->>'width')::float8
            ELSE 0
        END AS w,
        CASE
            WHEN COALESCE(document_snapshot->'document'->>'height', document_snapshot->>'height', '') ~ '^[0-9]+(\.[0-9]+)?$' THEN COALESCE(document_snapshot->'document'->>'height', document_snapshot->>'height')::float8
            WHEN COALESCE(project_document->>'height', '') ~ '^[0-9]+(\.[0-9]+)?$' THEN (project_document->>'height')::float8
            ELSE 0
        END AS h,
        lower(COALESCE(NULLIF(document_snapshot->'document'->>'aspect_ratio', ''), NULLIF(document_snapshot->>'aspect_ratio', ''), NULLIF(project_document->>'aspect_ratio', ''), NULLIF(render_options->>'aspect_ratio', ''), '')) AS aspect
) dims;
$$;
-- +goose StatementEnd

ALTER TABLE stitch_jobs
    ADD COLUMN IF NOT EXISTS is_short boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS queue_orientation text NOT NULL DEFAULT '';

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION stitch_jobs_fill_queue_columns() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    project_document jsonb;
BEGIN
    IF TG_OP = 'UPDATE'
       AND NEW.document_snapshot IS NOT DISTINCT FROM OLD.document_snapshot
       AND NEW.render_options IS NOT DISTINCT FROM OLD.render_options
       AND NEW.segments IS NOT DISTINCT FROM OLD.segments
       AND NEW.duration_seconds IS NOT DISTINCT FROM OLD.duration_seconds
       AND NEW.range_start_us IS NOT DISTINCT FROM OLD.range_start_us
       AND NEW.range_end_us IS NOT DISTINCT FROM OLD.range_end_us
       AND NEW.project_id IS NOT DISTINCT FROM OLD.project_id
    THEN
        RETURN NEW;
    END IF;
    SELECT p.document INTO project_document FROM stitch_projects p WHERE p.id = NEW.project_id;
    NEW.is_short := stitch_export_is_short(NEW.document_snapshot, NEW.render_options, NEW.segments, NEW.duration_seconds, NEW.range_start_us, NEW.range_end_us);
    NEW.queue_orientation := stitch_export_orientation(NEW.document_snapshot, NEW.render_options, project_document);
    RETURN NEW;
END $$;
-- +goose StatementEnd

DROP TRIGGER IF EXISTS stitch_jobs_fill_queue_columns ON stitch_jobs;
CREATE TRIGGER stitch_jobs_fill_queue_columns
    BEFORE INSERT OR UPDATE OF document_snapshot, render_options, segments, duration_seconds, range_start_us, range_end_us, project_id
    ON stitch_jobs
    FOR EACH ROW EXECUTE FUNCTION stitch_jobs_fill_queue_columns();

UPDATE stitch_jobs AS j
SET is_short = stitch_export_is_short(j.document_snapshot, j.render_options, j.segments, j.duration_seconds, j.range_start_us, j.range_end_us),
    queue_orientation = stitch_export_orientation(j.document_snapshot, j.render_options, p.document)
FROM stitch_jobs AS src
LEFT JOIN stitch_projects AS p ON p.id = src.project_id
WHERE j.id = src.id;

-- +goose Down
DROP TRIGGER IF EXISTS stitch_jobs_fill_queue_columns ON stitch_jobs;
DROP FUNCTION IF EXISTS stitch_jobs_fill_queue_columns();
DROP FUNCTION IF EXISTS stitch_export_orientation(jsonb, jsonb, jsonb);
ALTER TABLE stitch_jobs DROP COLUMN IF EXISTS queue_orientation;
ALTER TABLE stitch_jobs DROP COLUMN IF EXISTS is_short;
