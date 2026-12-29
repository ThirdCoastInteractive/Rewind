-- Queries moved out of internal/storage/storage.go.
-- The SQL text matches the previous Go statement.

-- source: query
-- name: Query :many
SELECT id FROM videos WHERE channel_row_id=$1;

-- source: inline:Execute
-- name: StorageExecute :one
SELECT id FROM videos WHERE id=$1 AND deleted_at IS NULL FOR UPDATE;

-- source: inline:Execute
-- name: StorageExecute2 :one
SELECT id FROM channels WHERE id=$1 AND deleted_at IS NULL FOR UPDATE;

-- source: inline:Execute
-- name: StorageExecute3 :one
SELECT channel_row_id FROM videos WHERE id=$1;

-- source: inline:Execute
-- name: StorageExecute4 :one
SELECT id FROM channels WHERE id=$1 FOR UPDATE;

-- source: inline:Execute
-- name: StorageExecute5 :exec
UPDATE clips SET archived_at=now() WHERE video_id = ANY($1::uuid[]) AND archived_at IS NULL;

-- source: inline:Execute
-- name: StorageExecute6 :exec
UPDATE videos SET deleted_at=now(), purge_after=$2 WHERE id=$1 AND deleted_at IS NULL;

-- source: inline:Execute
-- name: StorageExecute7 :exec
UPDATE channels SET deleted_at=now(), purge_after=$2 WHERE id=$1 AND deleted_at IS NULL;

-- source: inline:Execute
-- name: StorageExecute8 :exec
UPDATE videos SET deleted_at=now(), purge_after=$2 WHERE channel_row_id=$1 AND deleted_at IS NULL;

-- source: inline:Execute
-- name: StorageExecute9 :one
INSERT INTO storage_deletions(target_kind,target_id,actor,dry_run,force,bytes_freed,files,blockers,status) VALUES($1,$2,$3,false,$4,$5,$6,$7,'pending') RETURNING id;

-- source: inline:SetProtected
-- name: StorageSetProtected :execrows
UPDATE videos SET protected=$2, updated_at=now() WHERE id=$1 AND storage_purge_claimed_at IS NULL;

-- source: inline:SetProtected
-- name: StorageSetProtected2 :execrows
UPDATE channels SET protected=$2, updated_at=now() WHERE channels.id=$1
  AND NOT EXISTS (SELECT 1 FROM videos WHERE channel_row_id=$1 AND storage_purge_claimed_at IS NOT NULL);

-- A new full download can undo a pending per-video deletion by the same user.
-- Background work, an older download, and other users' requests cannot restore it.
-- name: StorageLockVideoForRearchive :one
SELECT v.id
FROM videos v
JOIN download_jobs d ON d.id = sqlc.arg(download_job_id)
JOIN user_download_requests r ON r.download_job_id = d.id
    AND r.user_id = d.archived_by AND r.tenant_id = v.tenant_id
WHERE v.id = sqlc.arg(video_id)
    AND d.kind = 'video' AND d.status = 'succeeded' AND NOT d.refresh
    AND v.deleted_at < d.created_at AND v.deleted_at < r.requested_at
    AND v.storage_purge_claimed_at IS NULL
    AND NOT EXISTS (SELECT 1 FROM channels c WHERE c.id = v.channel_row_id
        AND (c.deleted_at IS NOT NULL OR c.storage_purge_claimed_at IS NOT NULL))
    AND EXISTS (SELECT 1 FROM storage_deletions s WHERE s.target_kind = 'video'
        AND s.target_id = v.id AND s.actor = r.user_id::text
        AND s.created_at >= v.deleted_at AND s.created_at < d.created_at
        AND s.status IN ('pending', 'retry', 'blocked') AND s.purged_at IS NULL)
FOR UPDATE OF v;

-- source: inline:Restore
-- name: StorageRestore :execrows
UPDATE videos v SET deleted_at=NULL,purge_after=NULL,updated_at=now()
WHERE v.id=$1 AND v.deleted_at IS NOT NULL AND v.storage_purge_claimed_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM channels c WHERE c.id=v.channel_row_id AND c.storage_purge_claimed_at IS NOT NULL);

-- source: inline:Restore
-- name: StorageRestore2 :exec
UPDATE storage_deletions SET status='restored' WHERE target_kind='video' AND target_id=$1 AND purged_at IS NULL AND status IN ('pending','retry','blocked');

-- source: inline:Restore
-- name: StorageRestore3 :one
SELECT purge_after FROM channels WHERE channels.id=$1 AND channels.deleted_at IS NOT NULL AND channels.storage_purge_claimed_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM videos WHERE channel_row_id=$1 AND storage_purge_claimed_at IS NOT NULL) FOR UPDATE;

-- source: inline:Restore
-- name: StorageRestore4 :exec
UPDATE channels SET deleted_at=NULL,purge_after=NULL,updated_at=now() WHERE id=$1;

-- source: inline:Restore
-- name: StorageRestore5 :exec
UPDATE videos SET deleted_at=NULL,purge_after=NULL,updated_at=now() WHERE channel_row_id=$1 AND deleted_at IS NOT NULL AND purge_after=$2;

-- source: inline:Restore
-- name: StorageRestore6 :exec
UPDATE storage_deletions SET status='restored' WHERE target_kind='channel' AND target_id=$1 AND purged_at IS NULL AND status IN ('pending','retry','blocked');

-- source: inline:PurgeDue
-- name: StoragePurgeDue :many
SELECT storage_deletions.id,storage_deletions.target_kind,storage_deletions.target_id,storage_deletions.files FROM storage_deletions WHERE storage_deletions.status IN ('pending','retry','blocked') AND storage_deletions.purged_at IS NULL AND ((storage_deletions.target_kind='video' AND EXISTS(SELECT 1 FROM videos WHERE videos.id=storage_deletions.target_id AND videos.purge_after <= $1)) OR (storage_deletions.target_kind='channel' AND EXISTS(SELECT 1 FROM channels WHERE channels.id=storage_deletions.target_id AND channels.purge_after <= $1))) ORDER BY storage_deletions.created_at LIMIT 20;

-- source: inline:PurgeDue
-- name: StoragePurgeDue2 :one
SELECT id FROM storage_deletions WHERE id=$1 AND status IN ('pending','retry','blocked') AND purged_at IS NULL FOR UPDATE SKIP LOCKED;

-- source: inline:PurgeDue
-- name: StoragePurgeDue3 :one
SELECT channel_row_id FROM videos WHERE id=$1 AND deleted_at IS NOT NULL AND purge_after <= $2 FOR UPDATE;

-- source: inline:PurgeDue
-- name: StoragePurgeDue4 :one
SELECT id FROM channels WHERE id=$1 FOR UPDATE;

-- source: inline:PurgeDue
-- name: StoragePurgeDue5 :one
SELECT id FROM channels WHERE id=$1 AND deleted_at IS NOT NULL AND purge_after <= $2 FOR UPDATE;

-- source: inline:PurgeDue
-- name: StoragePurgeDue6 :one
SELECT count(*) FROM videos WHERE channel_row_id=$1 AND deleted_at IS NULL;

-- source: inline:PurgeDue
-- name: StoragePurgeDue7 :one
SELECT id FROM videos WHERE id=$1 FOR UPDATE;

-- source: inline:PurgeDue
-- name: StoragePurgeDue8 :exec
DELETE FROM channels WHERE id=$1;

-- source: inline:PurgeDue
-- name: StoragePurgeDue9 :exec
UPDATE storage_deletions SET status='purged',purged_at=now() WHERE id=$1;

-- source: inline:PurgeDue
-- name: StoragePurgeDue10 :exec
UPDATE storage_deletions SET status='blocked' WHERE id=$1;

-- source: inline:PurgeDue
-- name: StoragePurgeDue11 :exec
UPDATE storage_deletions SET status='retry' WHERE id=$1;

-- source: inline:blockersForVideo
-- name: StorageBlockersForVideo :many
SELECT id::text,title FROM clips WHERE video_id=$1 AND archived_at IS NULL;

-- source: inline:blockersForVideo
-- name: StorageBlockersForVideo2 :many
SELECT p.id::text AS id,p.title FROM storage_project_video_refs r
JOIN stitch_projects p ON p.id=r.project_id
WHERE r.video_id=($1::text)::uuid AND p.archived_at IS NULL;

-- name: StorageRenderBlockersForVideo :many
SELECT j.id::text AS id, j.title FROM storage_render_video_refs r
JOIN stitch_jobs j ON j.id=r.job_id
WHERE r.video_id=sqlc.arg(video_id) AND j.status IN ('queued','processing');

-- name: StorageAssignmentBlockersForVideo :many
SELECT j.id::text AS id, j.title FROM editorial_sources r
JOIN editorial_jobs j ON j.id=r.job_id
WHERE r.video_id=sqlc.arg(video_id)
ORDER BY j.id;

-- source: inline:blockersForVideo
-- name: StorageBlockersForVideo3 :many
-- A finished export has its own file outside the video's download directory.
-- Preserve its database record until that file can be handled explicitly.
SELECT ce.id::text,'Clip export' FROM clip_exports ce JOIN clips cl ON cl.id=ce.clip_id
WHERE cl.video_id=$1 AND (ce.status IN ('processing','queued') OR btrim(COALESCE(ce.file_path,'')) <> '');

-- source: inline:blockersForVideo
-- name: StorageBlockersForVideo4 :many
SELECT id::text,'Compose export' FROM compose_jobs WHERE video_id=$1 AND status IN ('processing','queued');

-- source: inline:blockersForVideo
-- name: StorageBlockersForVideo5 :many
SELECT id::text,state FROM voice_campaign_targets WHERE video_id=$1;

-- name: StorageActiveJobsForVideo :many
SELECT d.id::text AS id, 'download_job'::text AS kind FROM download_jobs d
WHERE d.video_id=sqlc.arg(video_id) AND d.status::text IN ('queued','processing')
UNION ALL
SELECT i.id::text AS id, 'ingest_job'::text AS kind FROM ingest_jobs i
WHERE i.video_id=sqlc.arg(video_id) AND i.status::text IN ('queued','processing')
UNION ALL
SELECT m.id::text AS id, 'ml_job'::text AS kind FROM ml_jobs m
WHERE m.video_id=sqlc.arg(video_id) AND m.status::text IN ('queued','processing','waiting_model','waiting_assets','retry_wait','paused');

-- source: inline:childRowCounts
-- name: StorageChildRowCounts :many
SELECT child.relname,a.attname FROM pg_constraint fk JOIN pg_class child ON child.oid=fk.conrelid JOIN pg_attribute a ON a.attrelid=fk.conrelid AND a.attnum=fk.conkey[1] WHERE fk.contype='f' AND fk.confrelid='videos'::regclass ORDER BY child.relname,a.attname;

-- source: inline:deleteVideoRow
-- name: StorageDeleteVideoRow :many
SELECT child.relname,a.attname FROM pg_constraint fk JOIN pg_class child ON child.oid=fk.conrelid JOIN pg_attribute a ON a.attrelid=fk.conrelid AND a.attnum=fk.conkey[1] WHERE fk.contype='f' AND fk.confrelid='videos'::regclass ORDER BY child.relname;

-- source: inline:deleteVideoRow
-- name: StorageDeleteVideoRow2 :exec
DELETE FROM videos WHERE id=$1;
