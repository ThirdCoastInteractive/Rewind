-- name: EditorialPreviewCapacity :one
SELECT count(*) AS active, count(*) FILTER (WHERE owner_id=sqlc.arg(owner_id)) AS personal
FROM editorial_previews WHERE status IN ('queued','running');

-- name: EditorialPreviewCreate :one
INSERT INTO editorial_previews(owner_id,actor,project_id,job_id,revision,kind,ranges)
VALUES(sqlc.arg(owner_id),sqlc.arg(actor),sqlc.arg(project_id),sqlc.narg(job_id),sqlc.arg(revision),sqlc.arg(kind),sqlc.arg(ranges))
RETURNING *;

-- name: EditorialPreviewRead :one
SELECT * FROM editorial_previews
WHERE owner_id=sqlc.arg(owner_id) AND project_id=sqlc.arg(project_id)
 AND (sqlc.narg(task_id)::uuid IS NULL OR id=sqlc.narg(task_id))
 AND (sqlc.narg(job_id)::uuid IS NULL OR job_id=sqlc.narg(job_id))
ORDER BY created_at DESC,id DESC LIMIT 1;

-- name: EditorialPreviewCancel :one
UPDATE editorial_previews SET status='cancelled',lease_id=NULL,lease_until=NULL,updated_at=now(),error=''
WHERE owner_id=sqlc.arg(owner_id) AND project_id=sqlc.arg(project_id) AND id=sqlc.arg(task_id)
 AND revision=sqlc.arg(revision) AND status IN ('queued','running')
 AND (sqlc.narg(job_id)::uuid IS NULL OR job_id=sqlc.narg(job_id))
RETURNING *;

-- name: EditorialPreviewClaim :one
WITH next_item AS (
 SELECT p.id FROM editorial_previews p
 WHERE ((p.status='queued' AND p.available_at<=now()) OR (p.status='running' AND p.lease_until<now()))
 AND (SELECT count(*) FROM editorial_previews x WHERE x.status='running' AND x.lease_until>=now()) < 2
 ORDER BY p.available_at,p.created_at,p.id FOR UPDATE SKIP LOCKED LIMIT 1
)
UPDATE editorial_previews t SET status='running',lease_id=gen_random_uuid(),lease_until=now()+interval '30 seconds',
 attempts=t.attempts+1,updated_at=now(),error=''
FROM next_item WHERE t.id=next_item.id RETURNING t.*;

-- name: EditorialPreviewRenew :one
UPDATE editorial_previews t SET lease_until=now()+interval '30 seconds'
WHERE t.id=sqlc.arg(task_id) AND t.lease_id=sqlc.arg(lease_id) AND t.lease_until>now() AND t.status='running'
RETURNING t.id;

-- name: EditorialPreviewAllowed :one
SELECT EXISTS(
 SELECT 1 FROM editorial_previews t
 JOIN users u ON u.id=t.owner_id AND u.enabled
 JOIN stitch_projects p ON p.id=t.project_id AND p.revision=t.revision AND p.archived_at IS NULL AND p.review_status<>'dropped'
 LEFT JOIN editorial_jobs j ON j.id=t.job_id
 WHERE t.id=sqlc.arg(task_id) AND t.lease_id=sqlc.arg(lease_id)
 AND t.lease_until>now() AND t.status='running'
 AND (t.job_id IS NULL OR (j.status='active' AND j.owner_id=t.owner_id))
 AND (p.created_by=t.owner_id OR EXISTS(SELECT 1 FROM stitch_project_grants g WHERE g.project_id=p.id AND g.user_id=t.owner_id AND g.role='editor'))
 AND (t.actor IN ('human:'||t.owner_id::text,'local:'||t.owner_id::text)
  OR EXISTS(SELECT 1 FROM api_tokens a WHERE a.user_id=t.owner_id AND t.actor='token:'||a.id::text AND a.revoked_at IS NULL AND a.scopes @> ARRAY['mcp:read','mcp:write']::text[]))
);

-- name: EditorialPreviewCheckpoint :one
UPDATE editorial_previews t SET results=sqlc.arg(results),attempts=0,
 status=CASE WHEN sqlc.arg(done)::boolean THEN 'complete' ELSE 'running' END,
 lease_until=CASE WHEN sqlc.arg(done)::boolean THEN NULL ELSE now()+interval '30 seconds' END,
 lease_id=CASE WHEN sqlc.arg(done)::boolean THEN NULL ELSE t.lease_id END,updated_at=now()
WHERE t.id=sqlc.arg(task_id) AND t.lease_id=sqlc.arg(lease_id) AND t.lease_until>now() AND status='running'
RETURNING t.id;

-- name: EditorialPreviewRelease :execrows
UPDATE editorial_previews SET status=CASE WHEN sqlc.arg(retry)::boolean THEN 'queued' ELSE 'failed' END,
 error=sqlc.arg(reason),lease_id=NULL,lease_until=NULL,updated_at=now(),available_at=now()+interval '2 seconds'
WHERE id=sqlc.arg(task_id) AND lease_id=sqlc.arg(lease_id) AND status='running';
