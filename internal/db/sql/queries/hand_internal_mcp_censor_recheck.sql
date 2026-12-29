-- Queries moved out of internal/mcp/censor_recheck.go.
-- The SQL text matches the previous Go statement.

-- source: censorRecheckOneSQL
-- name: CensorRecheckOne :many
SELECT j.id::text, j.document_snapshot, j.censor_result, j.finished_at
FROM stitch_jobs j
WHERE j.project_id = $1
  AND COALESCE(j.render_kind, 'export') = 'export'
  AND j.status = 'ready'
  AND j.finished_at IS NOT NULL
ORDER BY j.finished_at DESC
LIMIT 1;

-- source: censorRecheckOneNoColumnSQL
-- name: CensorRecheckOneNoColumn :many
SELECT j.id::text, j.document_snapshot, NULL::jsonb, j.finished_at
FROM stitch_jobs j
WHERE j.project_id = $1
  AND COALESCE(j.render_kind, 'export') = 'export'
  AND j.status = 'ready'
  AND j.finished_at IS NOT NULL
ORDER BY j.finished_at DESC
LIMIT 1;

-- source: censorRecheckAllSQL
-- name: CensorRecheckAll :many
SELECT DISTINCT ON (j.project_id)
       j.project_id::text, j.id::text, j.document_snapshot, j.censor_result, j.finished_at
FROM stitch_jobs j
JOIN stitch_projects p ON p.id = j.project_id
WHERE COALESCE(j.render_kind, 'export') = 'export'
  AND j.status = 'ready'
  AND j.finished_at IS NOT NULL
  AND (
        p.created_by = $1
        OR EXISTS (
            SELECT 1 FROM stitch_project_grants g
            WHERE g.project_id = p.id AND g.user_id = $1 AND g.role = 'editor'
        )
        OR EXISTS (SELECT 1 FROM users u WHERE u.id = $1 AND u.role = 'admin')
  )
ORDER BY j.project_id, j.finished_at DESC;

-- source: censorRecheckAllNoColumnSQL
-- name: CensorRecheckAllNoColumn :many
SELECT DISTINCT ON (j.project_id)
       j.project_id::text, j.id::text, j.document_snapshot, NULL::jsonb, j.finished_at
FROM stitch_jobs j
JOIN stitch_projects p ON p.id = j.project_id
WHERE COALESCE(j.render_kind, 'export') = 'export'
  AND j.status = 'ready'
  AND j.finished_at IS NOT NULL
  AND (
        p.created_by = $1
        OR EXISTS (
            SELECT 1 FROM stitch_project_grants g
            WHERE g.project_id = p.id AND g.user_id = $1 AND g.role = 'editor'
        )
        OR EXISTS (SELECT 1 FROM users u WHERE u.id = $1 AND u.role = 'admin')
  )
ORDER BY j.project_id, j.finished_at DESC;
