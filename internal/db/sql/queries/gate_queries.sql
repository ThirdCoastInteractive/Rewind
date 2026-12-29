-- NoteStitchExportAttempt adds one failure to the shared budget.
-- A revision already in needs_attention is not counted again.
-- name: NoteStitchExportAttempt :one
WITH job AS (
    SELECT project_id, COALESCE(project_revision, 0) AS project_revision
    FROM stitch_jobs
    WHERE id = sqlc.arg(job_id) AND project_id IS NOT NULL
),
blocked AS (
    SELECT a.status
    FROM stitch_export_attempts a
    JOIN job ON job.project_id = a.project_id AND job.project_revision = a.project_revision
    WHERE a.status = 'needs_attention'
    LIMIT 1
),
kept AS (
    SELECT a.attempts
    FROM stitch_export_attempts a
    JOIN job ON job.project_id = a.project_id AND job.project_revision = a.project_revision
    WHERE a.failure_class = sqlc.arg(failure_class)
      AND a.error_text = left(sqlc.arg(error_text), 1000)
),
upserted AS (
    INSERT INTO stitch_export_attempts (project_id, project_revision, failure_class, error_text, attempts, status)
    SELECT job.project_id, job.project_revision, sqlc.arg(failure_class), left(sqlc.arg(error_text), 1000), 1,
           CASE WHEN sqlc.arg(failure_class) = 'deterministic' OR sqlc.arg(cap)::int <= 1 THEN 'needs_attention' ELSE 'open' END
    FROM job
    WHERE NOT EXISTS (SELECT 1 FROM blocked)
    ON CONFLICT (project_id, project_revision, failure_class, error_text) DO UPDATE
    SET attempts = CASE
            WHEN stitch_export_attempts.status = 'needs_attention' THEN stitch_export_attempts.attempts
            ELSE stitch_export_attempts.attempts + 1
        END,
        status = CASE
            WHEN stitch_export_attempts.status = 'needs_attention' THEN 'needs_attention'
            WHEN stitch_export_attempts.attempts + 1 >= sqlc.arg(cap)::int THEN 'needs_attention'
            ELSE 'open'
        END,
        updated_at = now()
    RETURNING status, attempts
)
SELECT COALESCE(upserted.status, 'needs_attention')::text AS status,
       COALESCE(upserted.attempts, kept.attempts, 0)::int AS attempts,
       CASE WHEN EXISTS (SELECT 1 FROM blocked) THEN 'needs_attention' ELSE '' END::text AS old_status
FROM job
LEFT JOIN upserted ON true
LEFT JOIN kept ON true;

-- MarkExportNeedsAttention shows the terminal state on the export row.
-- name: MarkExportNeedsAttention :exec
UPDATE stitch_jobs
SET last_error = CASE
    WHEN COALESCE(last_error, '') LIKE 'needs_attention:%' THEN last_error
    ELSE 'needs_attention: ' || COALESCE(NULLIF(last_error, ''), left(sqlc.arg(error_text), 1000))
END
WHERE id = sqlc.arg(job_id);

-- ExportFailureAlreadyRecorded is true when this export already emitted this error.
-- name: ExportFailureAlreadyRecorded :one
SELECT EXISTS (
    SELECT 1 FROM domain_events
    WHERE type = 'export.failed'
      AND data->>'export_id' = sqlc.arg(export_id)::text
      AND data->>'error' = sqlc.arg(error)::text
) AS recorded;

-- ListStitchSourceSpans returns the live source ranges on one project.
-- name: ListStitchSourceSpans :many
SELECT video_id, coverage::text AS coverage
FROM stitch_source_coverage
WHERE project_id = sqlc.arg(project_id)
ORDER BY video_id;
