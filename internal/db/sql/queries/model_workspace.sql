-- name: ModelWorkspaceState :one
SELECT settings,revision,
 EXISTS (SELECT 1 FROM download_jobs WHERE status='processing') AS recording,
 EXISTS (SELECT 1 FROM stitch_jobs WHERE status='processing') OR EXISTS (SELECT 1 FROM clip_exports WHERE status='processing') AS encoding,
 EXISTS (SELECT 1 FROM ml_jobs WHERE status='processing') AS processing,
 EXISTS (SELECT 1 FROM agent_runs WHERE status='running') AS editing
FROM model_preferences WHERE singleton;

-- name: SaveModelPreferences :one
UPDATE model_preferences SET settings=$1,updated_by=$2,revision=revision+1,updated_at=now() WHERE singleton AND revision=$3 RETURNING revision;

-- name: SaveHardwareScan :exec
INSERT INTO model_hardware_scans(fingerprint,hardware,requested_by) VALUES($1,$2,$3);

-- name: HardwareHistory :many
SELECT hardware FROM model_hardware_scans ORDER BY id DESC LIMIT 10;

-- name: QueueModelBenchmark :one
INSERT INTO model_benchmarks(requested_by,model,digest,fingerprint,level,config) VALUES($1,$2,$3,$4,$5,$6) RETURNING id;

-- name: ModelBenchmarkHistory :many
SELECT (to_jsonb(b)-'config'-'lease'-'requested_by')::jsonb AS entry FROM model_benchmarks b ORDER BY created_at DESC LIMIT 100;

-- name: CancelModelBenchmark :one
UPDATE model_benchmarks SET status='cancelled',updated_at=now(),lease=NULL,lease_until=NULL WHERE id=$1 AND status IN ('running','queued') RETURNING id;

-- name: ClaimModelBenchmark :one
UPDATE model_benchmarks SET lease=gen_random_uuid(),lease_until=now()+interval '45 seconds',updated_at=now(),status='running',attempts=attempts+1
 WHERE id=(SELECT id FROM model_benchmarks WHERE status='queued' OR (status='running' AND lease_until<now()) ORDER BY created_at LIMIT 1 FOR UPDATE SKIP LOCKED)
RETURNING *;

-- name: HeartbeatModelBenchmark :execrows
UPDATE model_benchmarks SET lease_until=now()+interval '45 seconds',updated_at=now() WHERE id=$1 AND lease=$2 AND status='running';

-- name: FinishModelBenchmark :execrows
UPDATE model_benchmarks SET metrics=$3,status=$4,error=$5,lease=NULL,lease_until=NULL,updated_at=now() WHERE id=$1 AND lease=$2 AND status='running';

-- name: ModelBenchmarkExcerpt :one
SELECT left(t.text,3500)::text FROM video_transcripts t JOIN videos v ON v.id=t.video_id
 WHERE v.id=$1 AND v.archived_by=$2 AND t.text<>'' ORDER BY (t.lang='en') DESC LIMIT 1;

-- name: ControlModelOperation :one
UPDATE model_operations SET status=sqlc.arg(next)::text, updated_at=now() WHERE id=$1 AND status=ANY(sqlc.arg(previous)::text[]) RETURNING id;

-- name: ModelOperationStatus :one
SELECT status FROM model_operations WHERE id=$1;

-- name: FinishRunningModelOperation :exec
UPDATE model_operations SET status=$2, progress=$3,updated_at=now() WHERE id=$1 AND status='running';
