-- Queries moved out of internal/mcp/censor_check.go.
-- The SQL text matches the previous Go statement.

-- source: exportCensorLookupSQL
-- name: ExportCensorLookup :many
SELECT COALESCE(j.project_revision, 0), j.censor_result
FROM stitch_jobs j
JOIN stitch_projects p ON p.id = j.project_id
WHERE j.id = $1
  AND (
        p.created_by = $2
        OR j.created_by = $2
        OR EXISTS (
            SELECT 1 FROM stitch_project_grants g
            WHERE g.project_id = p.id AND g.user_id = $2 AND g.role = 'editor'
        )
        OR EXISTS (SELECT 1 FROM users u WHERE u.id = $2 AND u.role = 'admin')
  );

-- source: exportCensorLookupNoColumnSQL
-- name: ExportCensorLookupNoColumn :many
SELECT COALESCE(j.project_revision, 0), NULL::jsonb
FROM stitch_jobs j
JOIN stitch_projects p ON p.id = j.project_id
WHERE j.id = $1
  AND (
        p.created_by = $2
        OR j.created_by = $2
        OR EXISTS (
            SELECT 1 FROM stitch_project_grants g
            WHERE g.project_id = p.id AND g.user_id = $2 AND g.role = 'editor'
        )
        OR EXISTS (SELECT 1 FROM users u WHERE u.id = $2 AND u.role = 'admin')
  );
