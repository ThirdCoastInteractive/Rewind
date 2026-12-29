-- Queries moved out of internal/db/stitch_lease.go.
-- The SQL text matches the previous Go statement.

-- source: inline:StitchLeaseSnapshot
-- name: StitchLeaseStitchLeaseSnapshot :one
SELECT status::text, COALESCE(locked_by, '')
		FROM stitch_jobs
		WHERE id = $1;

-- source: inline:TouchStitchLease
-- name: StitchLeaseTouchStitchLease :execrows
UPDATE stitch_jobs
		SET updated_at = now()
		WHERE id = $1 AND status = 'processing' AND locked_by = $2;

-- source: inline:SetReadyStitchJobLoudness
-- name: StitchLeaseSetReadyStitchJobLoudness :exec
UPDATE stitch_jobs SET loudness_lufs=$2, updated_at=now() WHERE id=$1 AND status='ready';

-- source: inline:SetStitchJobPIDOwned
-- name: StitchLeaseSetStitchJobPIDOwned :execrows
UPDATE stitch_jobs
		SET pid = $3, updated_at = now()
		WHERE id = $1 AND status = 'processing' AND locked_by = $2;

-- source: inline:FinishStitchJobReadyOwned
-- name: StitchLeaseFinishStitchJobReadyOwned :execrows
UPDATE stitch_jobs
		SET status = 'ready',
		    file_path = $2,
		    size_bytes = $3,
		    duration_seconds = $4,
		    progress_pct = 100,
		    finished_at = now(),
		    locked_at = NULL,
		    locked_by = NULL,
		    pid = NULL,
		    last_accessed_at = now(),
		    updated_at = now()
		WHERE id = $1 AND status = 'processing' AND locked_by = $5;

-- source: inline:FinishStitchJobErrorOwned
-- name: StitchLeaseFinishStitchJobErrorOwned :execrows
UPDATE stitch_jobs
		SET status = 'error',
		    last_error = $2,
		    finished_at = now(),
		    locked_at = NULL,
		    locked_by = NULL,
		    pid = NULL,
		    updated_at = now()
		WHERE id = $1 AND status = 'processing' AND locked_by = $3;
