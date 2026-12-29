-- Queries moved out of internal/encode/stitch.go.
-- The SQL text matches the previous Go statement.

-- source: exportQueueGateSQL
-- name: ExportQueueGate :one
SELECT paused, concurrency, memory_limit_bytes,
       (SELECT COUNT(*)::int FROM stitch_jobs WHERE status = 'processing' AND status <> 'cancelled' AND COALESCE(render_kind, 'export') = 'export')
FROM export_queue_control
WHERE id = true;

-- source: inline:finishStitchReadyDeduplicated
-- name: StitchFinishStitchReadyDeduplicated :one
SELECT project_id, output_settings_hash, render_kind FROM stitch_jobs WHERE id=$1;

-- source: inline:finishStitchReadyDeduplicated
-- name: StitchFinishStitchReadyDeduplicated2 :one
SELECT pg_advisory_xact_lock(hashtextextended($1,0));

-- source: inline:finishStitchReadyDeduplicated
-- name: StitchFinishStitchReadyDeduplicated3 :one
SELECT id FROM stitch_jobs WHERE project_id=$1 AND status='ready' AND COALESCE(render_kind,'export')='export' AND file_deleted_at IS NULL AND COALESCE(retention_reason, '') NOT LIKE 'censor timing changed;%' AND COALESCE(retention_reason, '') NOT LIKE 'YouTube unavailable;%' ORDER BY COALESCE(project_revision,0) DESC, created_at DESC, id DESC LIMIT 1 FOR UPDATE;

-- source: inline:finishStitchReadyDeduplicated
-- name: StitchFinishStitchReadyDeduplicated4 :exec
UPDATE stitch_jobs SET
			superseded_at = CASE WHEN id=$2 THEN NULL ELSE COALESCE(superseded_at,NOW()) END,
			superseded_by = CASE WHEN id=$2 THEN NULL ELSE $2 END,
			retention_reason = CASE WHEN id=$2 THEN '' ELSE 'superseded; pending derived file cleanup' END,
			updated_at = NOW()
			WHERE project_id=$1 AND status='ready' AND COALESCE(render_kind,'export')='export' AND file_deleted_at IS NULL AND COALESCE(retention_reason, '') NOT LIKE 'censor timing changed;%' AND COALESCE(retention_reason, '') NOT LIKE 'YouTube unavailable;%';

-- source: inline:cleanupSupersededExportFiles
-- name: StitchCleanupSupersededExportFiles :many
SELECT id,file_path FROM stitch_jobs WHERE project_id=$1 AND status='ready' AND COALESCE(render_kind,'export')='export' AND superseded_at IS NOT NULL AND id<>$2 AND file_path<>'' AND COALESCE(retention_reason, '') NOT LIKE 'censor timing changed;%' AND COALESCE(retention_reason, '') NOT LIKE 'YouTube unavailable;%' ORDER BY superseded_at,id LIMIT 100;

-- source: inline:retireOlderExportRevisions
-- name: StitchListProjectsWithOlderExports :many
SELECT project_id FROM stitch_jobs
WHERE status='ready' AND COALESCE(render_kind,'export')='export'
  AND superseded_at IS NULL AND file_deleted_at IS NULL AND project_id IS NOT NULL AND COALESCE(retention_reason, '') NOT LIKE 'YouTube unavailable;%'
GROUP BY project_id HAVING count(*) > 1 ORDER BY min(created_at), project_id LIMIT 25;

-- source: inline:backfillLegacyStitchSettings
-- name: StitchBackfillLegacyStitchSettings :many
SELECT id,project_id,render_options FROM stitch_jobs WHERE status='ready' AND COALESCE(render_kind,'export')='export' AND output_settings_hash IS NULL AND retention_reason NOT LIKE 'legacy settings unavailable%' AND COALESCE(retention_reason, '') NOT LIKE 'YouTube unavailable;%' AND file_deleted_at IS NULL ORDER BY created_at,id LIMIT 500;

-- source: inline:backfillLegacyStitchSettings
-- name: StitchBackfillLegacyStitchSettings2 :one
SELECT pg_advisory_xact_lock(hashtextextended($1,0));

-- source: inline:backfillLegacyStitchSettings
-- name: StitchBackfillLegacyStitchSettings3 :one
SELECT id FROM stitch_jobs WHERE id=$1 FOR UPDATE;

-- source: inline:backfillLegacyStitchSettings
-- name: StitchBackfillLegacyStitchSettings4 :exec
UPDATE stitch_jobs SET retention_reason='legacy settings unavailable; retained because stored render_options are incomplete or invalid',updated_at=NOW() WHERE id=$1 AND status='ready' AND output_settings_hash IS NULL;

-- source: inline:backfillLegacyStitchSettings
-- name: StitchBackfillLegacyStitchSettings5 :exec
UPDATE stitch_jobs SET output_settings_hash=$2 WHERE id=$1 AND status='ready' AND output_settings_hash IS NULL;

-- source: inline:backfillLegacyStitchSettings
-- name: StitchBackfillLegacyStitchSettings6 :exec
WITH ranked AS (
 SELECT stitch_jobs.id,first_value(stitch_jobs.id) OVER (ORDER BY COALESCE(stitch_jobs.project_revision,0) DESC,stitch_jobs.created_at DESC,stitch_jobs.id DESC) AS winner
 FROM stitch_jobs WHERE stitch_jobs.project_id=$1 AND stitch_jobs.output_settings_hash=$2 AND stitch_jobs.status='ready' AND stitch_jobs.file_deleted_at IS NULL AND COALESCE(retention_reason, '') NOT LIKE 'YouTube unavailable;%'
)
UPDATE stitch_jobs sj SET
 superseded_at=CASE WHEN sj.id=ranked.winner THEN NULL ELSE COALESCE(sj.superseded_at,NOW()) END,
 superseded_by=CASE WHEN sj.id=ranked.winner THEN NULL ELSE ranked.winner END,
 retention_reason=CASE WHEN sj.id=ranked.winner THEN '' ELSE COALESCE(NULLIF(sj.retention_reason,''),'superseded; pending derived file cleanup') END,
 updated_at=NOW()
FROM ranked WHERE sj.id=ranked.id AND (sj.superseded_at IS DISTINCT FROM CASE WHEN sj.id=ranked.winner THEN NULL ELSE COALESCE(sj.superseded_at,NOW()) END OR sj.superseded_by IS DISTINCT FROM CASE WHEN sj.id=ranked.winner THEN NULL ELSE ranked.winner END OR sj.retention_reason IS DISTINCT FROM CASE WHEN sj.id=ranked.winner THEN '' ELSE COALESCE(NULLIF(sj.retention_reason,''),'superseded; pending derived file cleanup') END);

-- source: inline:cleanupOneSupersededExport
-- name: StitchCleanupOneSupersededExport :one
SELECT pg_advisory_xact_lock(hashtextextended('stitch-export:' || $1::uuid::text, 0));

-- source: inline:cleanupOneSupersededExport
-- name: StitchCleanupOneSupersededExport2 :one
SELECT file_path, retention_reason, status='ready' AND superseded_at IS NOT NULL AND file_deleted_at IS NULL, COALESCE(poster_path,'') AS poster_path FROM stitch_jobs WHERE id=$1 FOR UPDATE;

-- source: inline:cleanupOneSupersededExport
-- name: StitchCleanupOneSupersededExport3 :one
SELECT
 EXISTS(SELECT 1 FROM youtube_uploads WHERE export_kind='stitch' AND export_id=$1 AND status IN ('uploading','unknown'))
 OR EXISTS(SELECT 1 FROM stitch_jobs WHERE stitch_jobs.id<>$1 AND stitch_jobs.file_path=$2)
 OR EXISTS(SELECT 1 FROM clip_exports WHERE clip_exports.file_path=$2)
 OR EXISTS(SELECT 1 FROM videos WHERE video_path=$2)
 OR EXISTS(SELECT 1 FROM stitch_jobs WHERE id<>$1 AND document_snapshot::text LIKE '%'||$1::text||'%')
	 OR EXISTS(SELECT 1 FROM stitch_projects WHERE document::text LIKE '%'||$1::text||'%');

-- source: inline:cleanupOneSupersededExport
-- name: StitchCleanupOneSupersededExport4 :exec
UPDATE stitch_jobs SET retention_reason='superseded; retained for active/retryable upload or project/file reference',updated_at=NOW() WHERE id=$1;

-- source: inline:cleanupOneSupersededExport
-- name: StitchCleanupOneSupersededExport5 :exec
UPDATE stitch_jobs SET retention_reason='superseded; retained because path is outside exports root or uses a symlink alias',updated_at=NOW() WHERE id=$1;

-- source: inline:cleanupOneSupersededExport
-- name: StitchCleanupOneSupersededExport6 :exec
UPDATE stitch_jobs SET retention_reason=$2,updated_at=NOW() WHERE id=$1;

-- source: inline:cleanupOneSupersededExport
-- name: StitchCleanupOneSupersededExport7 :exec
UPDATE stitch_jobs SET file_path='',poster_path='',size_bytes=0,file_deleted_at=NOW(),retention_reason='superseded; unreferenced derived export removed' WHERE id=$1 AND status='ready' AND superseded_at IS NOT NULL AND file_deleted_at IS NULL;

-- source: inline:retrySupersededExportCleanupLoop
-- name: StitchRetrySupersededExportCleanupLoop :many
-- Take one snapshot of the retry backlog per sweep. The former 40 batches
-- of 100 could revisit the same retained files on every iteration.
SELECT id FROM stitch_jobs
WHERE status='ready' AND superseded_at IS NOT NULL AND file_deleted_at IS NULL AND file_path<>''
  AND COALESCE(retention_reason, '') NOT LIKE 'censor timing changed;%' AND COALESCE(retention_reason, '') NOT LIKE 'YouTube unavailable;%'
ORDER BY updated_at,id LIMIT 4000;
