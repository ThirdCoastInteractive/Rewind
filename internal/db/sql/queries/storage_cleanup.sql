-- name: StorageCleanupLockItem :one
SELECT id, deletion_id, video_id, state, media_root, snapshot_ready, source_present, files, quarantine_path
FROM storage_cleanup_items WHERE id=sqlc.arg(id)
FOR UPDATE SKIP LOCKED;

-- name: StorageCleanupGetItem :one
SELECT id, deletion_id, video_id, state, media_root, snapshot_ready, source_present, files, quarantine_path
FROM storage_cleanup_items WHERE id=sqlc.arg(id);

-- name: StorageCleanupTryLease :one
SELECT pg_try_advisory_lock(hashtextextended('storage-cleanup:' || sqlc.arg(item_id)::text, 0))::boolean;

-- name: StorageCleanupReleaseLease :one
SELECT pg_advisory_unlock(hashtextextended('storage-cleanup:' || sqlc.arg(item_id)::text, 0))::boolean;

-- name: StorageCleanupLockClaimedVideo :one
SELECT id FROM videos WHERE id=sqlc.arg(id) AND storage_purge_claimed_at IS NOT NULL FOR UPDATE;

-- name: StorageCleanupAuthorizeFinalize :exec
SELECT set_config('rewind.cleanup_worker', 'on', true);

-- name: StorageCleanupMarkParentComplete :exec
UPDATE storage_deletions SET status=CASE WHEN cleanup_kind='media_release' THEN 'released' ELSE 'purged' END,purged_at=now() WHERE id=sqlc.arg(id);

-- name: StorageCleanupDeleteClaimedChannel :execrows
DELETE FROM channels c WHERE c.id=sqlc.arg(id) AND c.storage_purge_claimed_at IS NOT NULL
  AND NOT EXISTS(SELECT 1 FROM videos v WHERE v.channel_row_id=c.id);

-- name: StorageCleanupDueDeletions :many
SELECT d.id,d.target_kind,d.target_id FROM storage_deletions d
WHERE d.purged_at IS NULL AND d.status IN ('pending','retry','blocked','purging')
  AND (d.status <> 'blocked' OR NOT EXISTS (SELECT 1 FROM storage_cleanup_items x WHERE x.deletion_id=d.id)
    OR EXISTS (SELECT 1 FROM storage_cleanup_items x WHERE x.deletion_id=d.id AND x.state IN ('pending','retry') AND x.next_attempt_at <= now()))
  AND ((d.target_kind='video' AND EXISTS(SELECT 1 FROM videos v WHERE v.id=d.target_id AND v.deleted_at IS NOT NULL AND v.purge_after <= sqlc.arg(cutoff)))
    OR (d.target_kind='channel' AND EXISTS(SELECT 1 FROM channels c WHERE c.id=d.target_id AND c.deleted_at IS NOT NULL AND c.purge_after <= sqlc.arg(cutoff))))
ORDER BY d.created_at,d.id LIMIT 20;

-- name: StorageCleanupQueueVideo :exec
INSERT INTO storage_cleanup_items(deletion_id,video_id,media_root)
VALUES(sqlc.arg(deletion_id),sqlc.arg(video_id),sqlc.arg(media_root))
ON CONFLICT(deletion_id,video_id) DO NOTHING;

-- name: StorageCleanupCreatePreparation :one
INSERT INTO storage_deletions(id,target_kind,target_id,actor,dry_run,force,status,confirmed)
VALUES(sqlc.arg(id),sqlc.arg(target_kind),sqlc.arg(target_id),sqlc.arg(actor),false,sqlc.arg(force),'preparing',sqlc.arg(confirmed)) RETURNING id;

-- name: StorageCleanupCreatePreparingItem :exec
INSERT INTO storage_cleanup_items(id,deletion_id,video_id,state,media_root,files)
VALUES(sqlc.arg(id),sqlc.arg(deletion_id),sqlc.arg(video_id),'preparing',sqlc.arg(media_root),sqlc.arg(files)::jsonb);

-- name: StorageCleanupFinishPreparingItem :execrows
UPDATE storage_cleanup_items SET state='pending',snapshot_ready=true,source_present=sqlc.arg(source_present),files=sqlc.arg(files)::jsonb,updated_at=now()
WHERE id=sqlc.arg(id) AND state='preparing';

-- name: StorageCleanupCompletePreparation :execrows
UPDATE storage_deletions SET status='pending',bytes_freed=sqlc.arg(bytes_freed),files=sqlc.arg(files)::jsonb,blockers=sqlc.arg(blockers)::jsonb
WHERE id=sqlc.arg(id) AND status='preparing';

-- name: StorageCleanupSetMediaRelease :execrows
UPDATE storage_deletions SET cleanup_kind='media_release'
WHERE id=sqlc.arg(id) AND status='preparing' AND target_kind='video';

-- name: StorageCleanupCheckMediaRelease :one
SELECT EXISTS(SELECT 1 FROM videos WHERE id=sqlc.arg(id) AND media='file' AND deleted_at IS NULL AND video_path=sqlc.arg(video_path))::boolean;

-- name: StorageCleanupMediaPath :one
SELECT video_path FROM videos WHERE id=sqlc.arg(id) AND media='file' AND deleted_at IS NULL;

-- name: StorageCleanupFinalizeMediaRelease :execrows
UPDATE videos SET media='metadata', video_path=NULL, thumbnail_path=NULL,
    file_hash=NULL, file_size=NULL, assets_status='{}'::asset_status_map,
    storage_purge_claimed_at=NULL, deleted_at=NULL, purge_after=NULL, updated_at=now()
WHERE id=sqlc.arg(id) AND storage_purge_claimed_at IS NOT NULL AND media='file';

-- name: StorageCleanupFinalizeChosen :execrows
-- Clears only the source columns or generated-file columns this confirm chose.
UPDATE videos SET
    video_path = CASE WHEN sqlc.arg(clear_source)::boolean THEN NULL ELSE video_path END,
    file_hash = CASE WHEN sqlc.arg(clear_source)::boolean THEN NULL ELSE file_hash END,
    file_size = CASE WHEN sqlc.arg(clear_source)::boolean THEN NULL ELSE file_size END,
    media = CASE WHEN sqlc.arg(clear_source)::boolean THEN 'metadata' ELSE media END,
    thumbnail_path = CASE WHEN sqlc.arg(clear_generated)::boolean THEN NULL ELSE thumbnail_path END,
    assets_status = CASE
        WHEN sqlc.arg(clear_source)::boolean AND sqlc.arg(clear_generated)::boolean THEN assets_status - 'file_hash' - 'faststart' - 'thumbnail' - 'preview' - 'waveform' - 'seek' - 'captions_clean' - '_segment_capture'
        WHEN sqlc.arg(clear_source)::boolean THEN assets_status - 'file_hash' - 'faststart' - '_segment_capture'
        WHEN sqlc.arg(clear_generated)::boolean THEN assets_status - 'thumbnail' - 'preview' - 'waveform' - 'seek' - 'captions_clean'
        ELSE assets_status
    END,
    storage_purge_claimed_at = NULL,
    deleted_at = NULL,
    purge_after = NULL,
    updated_at = now()
WHERE id = sqlc.arg(id) AND storage_purge_claimed_at IS NOT NULL;

-- name: StorageCleanupVideoPaths :one
SELECT COALESCE(video_path, '')::text AS video_path FROM videos WHERE id = sqlc.arg(id);

-- name: StorageCleanupDeletionState :one
SELECT d.status,
       COALESCE((
           SELECT i.last_error FROM storage_cleanup_items i
           WHERE i.deletion_id = d.id AND i.last_error <> ''
           ORDER BY i.updated_at DESC LIMIT 1
       ), '')::text AS last_error
FROM storage_deletions d WHERE d.id = sqlc.arg(id);

-- name: StorageCleanupFailPreparation :exec
UPDATE storage_deletions SET status='preparation_failed' WHERE id=sqlc.arg(id) AND status='preparing';

-- name: StorageCleanupFinishFailedPreparation :exec
UPDATE storage_deletions SET status='preparation_failed_cleaned' WHERE id=sqlc.arg(id) AND status IN ('preparing','preparation_failed');

-- name: StorageCleanupQueueChannel :exec
INSERT INTO storage_cleanup_items(deletion_id,video_id,media_root)
SELECT sqlc.arg(deletion_id),v.id,sqlc.arg(media_root) FROM videos v
WHERE v.channel_row_id=sqlc.arg(channel_id) AND v.deleted_at IS NOT NULL AND v.purge_after <= sqlc.arg(cutoff)
ON CONFLICT(deletion_id,video_id) DO NOTHING;

-- name: StorageCleanupLockEligibleChannel :one
SELECT protected,storage_purge_claimed_at FROM channels
WHERE id=sqlc.arg(id) AND deleted_at IS NOT NULL AND purge_after <= sqlc.arg(cutoff)
FOR UPDATE;

-- name: StorageCleanupMarkChannel :exec
UPDATE channels SET storage_purge_claimed_at=COALESCE(storage_purge_claimed_at,now()) WHERE id=sqlc.arg(id);

-- name: StorageCleanupLiveChannelVideos :one
SELECT count(*)::bigint FROM videos WHERE channel_row_id=sqlc.arg(channel_id) AND (deleted_at IS NULL OR purge_after IS NULL OR purge_after > sqlc.arg(cutoff));

-- name: StorageCleanupChannelHasBlockers :one
SELECT EXISTS (
    SELECT 1 FROM videos v WHERE v.channel_row_id=sqlc.arg(channel_id) AND (
        v.protected
        OR EXISTS (SELECT 1 FROM channels c WHERE c.protected AND (c.id=v.channel_row_id OR (btrim(c.uploader)<>'' AND btrim(v.uploader)<>'' AND c.uploader=v.uploader)))
        OR EXISTS (SELECT 1 FROM clips cl WHERE cl.video_id=v.id AND cl.archived_at IS NULL)
        OR EXISTS (SELECT 1 FROM storage_project_video_refs r WHERE r.video_id=v.id)
        OR EXISTS (SELECT 1 FROM editorial_sources r WHERE r.video_id=v.id)
        OR EXISTS (SELECT 1 FROM storage_render_video_refs r WHERE r.video_id=v.id)
        OR EXISTS (SELECT 1 FROM clip_exports ce JOIN clips cl ON cl.id=ce.clip_id WHERE cl.video_id=v.id AND (ce.status::text IN ('queued','processing') OR btrim(COALESCE(ce.file_path,'')) <> ''))
        OR EXISTS (SELECT 1 FROM compose_jobs cj WHERE cj.video_id=v.id AND cj.status::text IN ('queued','processing'))
        OR EXISTS (SELECT 1 FROM voice_campaign_targets vt WHERE vt.video_id=v.id)
        OR EXISTS (SELECT 1 FROM download_jobs dj WHERE dj.video_id=v.id AND dj.status::text IN ('queued','processing'))
        OR EXISTS (SELECT 1 FROM ingest_jobs ij WHERE ij.video_id=v.id AND ij.status::text IN ('queued','processing'))
        OR EXISTS (SELECT 1 FROM ml_jobs mj WHERE mj.video_id=v.id AND mj.status::text IN ('queued','processing','waiting_model','waiting_assets','retry_wait','paused'))
    )
)::boolean;

-- name: StorageCleanupListItems :many
SELECT i.id,i.deletion_id,i.video_id,i.state,i.media_root,i.files,i.quarantine_path
FROM storage_cleanup_items i
WHERE i.media_root=sqlc.arg(media_root) AND i.next_attempt_at <= now() AND (
    i.state IN ('claimed','quarantined','committed','cancelled')
    OR (i.state IN ('pending','retry') AND EXISTS (
        SELECT 1 FROM videos v WHERE v.id=i.video_id AND v.deleted_at IS NOT NULL AND v.purge_after <= sqlc.arg(cutoff)
    ))
)
ORDER BY i.created_at,i.id LIMIT 20;

-- name: StorageCleanupSaveManifest :execrows
UPDATE storage_cleanup_items SET files=sqlc.arg(files)::jsonb,updated_at=now()
WHERE id=sqlc.arg(id) AND state IN ('pending','retry');

-- name: StorageCleanupMarkQuarantined :execrows
UPDATE storage_cleanup_items SET state='quarantined',quarantine_path=sqlc.arg(quarantine_path),last_error='',updated_at=now()
WHERE id=sqlc.arg(id) AND state='claimed';

-- name: StorageCleanupSetError :exec
UPDATE storage_cleanup_items SET last_error=sqlc.arg(last_error),next_attempt_at=now()+interval '5 minutes',updated_at=now() WHERE id=sqlc.arg(id);

-- name: StorageCleanupBlockUnprepared :execrows
UPDATE storage_cleanup_items SET state='blocked',last_error='Deletion predates verified file snapshots; restore and schedule it again.',updated_at=now()
WHERE id=sqlc.arg(id) AND state IN ('pending','retry') AND snapshot_ready=false;

-- name: StorageCleanupBlockParent :exec
UPDATE storage_deletions SET status='blocked' WHERE id=sqlc.arg(id) AND status IN ('pending','retry','blocked');

-- name: StorageCleanupRecordQueueError :exec
UPDATE storage_cleanup_items
SET last_error=sqlc.arg(last_error), next_attempt_at=now()+interval '5 minutes', updated_at=now()
WHERE deletion_id=sqlc.arg(deletion_id) AND state IN ('pending','retry');

-- name: StorageCleanupMarkCommitted :execrows
UPDATE storage_cleanup_items SET state='committed',last_error='',updated_at=now() WHERE id=sqlc.arg(id) AND state='quarantined';

-- name: StorageCleanupMarkComplete :execrows
UPDATE storage_cleanup_items SET state='complete',last_error='',updated_at=now() WHERE id=sqlc.arg(id) AND state='committed';

-- name: StorageCleanupRemaining :one
SELECT count(*)::bigint FROM storage_cleanup_items WHERE deletion_id=sqlc.arg(deletion_id) AND state <> 'complete';

-- name: StorageCleanupReadyParents :many
SELECT d.id FROM storage_deletions d WHERE d.status='purging'
  AND EXISTS (SELECT 1 FROM storage_cleanup_items i WHERE i.deletion_id=d.id)
  AND NOT EXISTS (SELECT 1 FROM storage_cleanup_items i WHERE i.deletion_id=d.id AND i.state <> 'complete')
ORDER BY d.created_at,d.id LIMIT 20;

-- name: StorageCleanupAbandonedPreparations :many
SELECT d.id FROM storage_deletions d WHERE d.status IN ('preparing','preparation_failed')
AND (NOT EXISTS (SELECT 1 FROM storage_cleanup_items i WHERE i.deletion_id=d.id AND i.state IN ('preparing','pending','retry','blocked'))
  OR EXISTS (SELECT 1 FROM storage_cleanup_items i WHERE i.deletion_id=d.id AND i.state IN ('preparing','pending','retry','blocked') AND i.next_attempt_at <= now()))
ORDER BY d.created_at,d.id LIMIT 20;

-- name: StorageCleanupRecent :many
SELECT d.id,d.target_kind,d.target_id,d.status,d.created_at,d.purged_at,
       count(i.id)::bigint AS total_items,
       count(i.id) FILTER (WHERE i.state='complete')::bigint AS completed_items,
       COALESCE(max(NULLIF(i.last_error,'')),'')::text AS last_error
FROM storage_deletions d LEFT JOIN storage_cleanup_items i ON i.deletion_id=d.id
GROUP BY d.id ORDER BY d.created_at DESC LIMIT 50;

-- name: StorageCleanupItemsForDeletion :many
SELECT id,video_id,state,media_root,files,snapshot_ready,source_present
FROM storage_cleanup_items WHERE deletion_id=sqlc.arg(deletion_id) AND state IN ('preparing','pending','retry','blocked') AND next_attempt_at <= now() ORDER BY id;

-- name: StorageCleanupFailedRemaining :one
SELECT count(*)::bigint FROM storage_cleanup_items WHERE deletion_id=sqlc.arg(deletion_id) AND state IN ('preparing','pending','retry','blocked');

-- name: StorageCleanupFinishFailedItem :execrows
UPDATE storage_cleanup_items SET state='cancelled_complete',last_error='',updated_at=now()
WHERE id=sqlc.arg(id) AND state IN ('preparing','pending','retry','blocked');

-- name: StorageCleanupMarkCancelledComplete :execrows
UPDATE storage_cleanup_items SET state='cancelled_complete',last_error='',updated_at=now() WHERE id=sqlc.arg(id) AND state='cancelled';

-- name: StorageCleanupCancelVideo :exec
UPDATE storage_cleanup_items SET state='cancelled',updated_at=now()
WHERE video_id=sqlc.arg(video_id) AND state IN ('pending','retry','blocked');

-- name: StorageCleanupCancelChannel :exec
UPDATE storage_cleanup_items i SET state='cancelled',updated_at=now()
FROM storage_deletions d WHERE i.deletion_id=d.id AND d.target_kind='channel'
  AND d.target_id=sqlc.arg(channel_id) AND d.purged_at IS NULL
  AND i.state IN ('pending','retry','blocked');

-- name: StorageCleanupLockDeletion :one
SELECT id, target_kind, target_id, status, cleanup_kind, confirmed
FROM storage_deletions WHERE id=sqlc.arg(id)
FOR UPDATE;

-- name: StorageCleanupGetDeletion :one
SELECT target_kind,target_id,status FROM storage_deletions WHERE id=sqlc.arg(id);

-- name: StorageCleanupVideoChannel :one
SELECT channel_row_id FROM videos WHERE id=sqlc.arg(id);

-- name: StorageCleanupLockChannel :one
SELECT protected FROM channels WHERE id=sqlc.arg(id) FOR UPDATE;

-- name: StorageCleanupLockVideo :one
SELECT id, channel_row_id, protected, storage_purge_claimed_at
FROM videos
WHERE id=sqlc.arg(id) AND deleted_at IS NOT NULL AND purge_after <= sqlc.arg(cutoff)
FOR UPDATE;

-- name: StorageCleanupLockUploader :exec
SELECT pg_advisory_xact_lock(hashtextextended('storage-protection:' || sqlc.arg(uploader)::text, 0));

-- name: StorageCleanupUnguardedReferences :many
SELECT child.relname::text AS table_name, COALESCE(a.attname,'')::text AS column_name
FROM pg_constraint fk JOIN pg_class child ON child.oid=fk.conrelid
LEFT JOIN pg_attribute a ON a.attrelid=child.oid AND a.attnum=fk.conkey[1]
WHERE fk.contype='f' AND fk.confrelid IN ('videos'::regclass,'clips'::regclass)
  AND (cardinality(fk.conkey)<>1 OR NOT EXISTS (
      SELECT 1 FROM pg_trigger t WHERE t.tgrelid=child.oid AND NOT t.tgisinternal
        AND t.tgenabled IN ('O', 'A')
        AND (t.tgtype::integer & 23) = 23
        AND t.tgfoid = CASE WHEN fk.confrelid = 'videos'::regclass
          THEN 'storage_guard_video_reference()'::regprocedure
          ELSE 'storage_guard_clip_reference()'::regprocedure END
        AND t.tgargs = convert_to(a.attname::text, 'UTF8') || decode('00', 'hex')
  ));

-- name: StorageCleanupMarkClaimed :execrows
UPDATE videos SET storage_purge_claimed_at=now()
WHERE id=sqlc.arg(id) AND storage_purge_claimed_at IS NULL;

-- name: StorageCleanupMarkItemClaimed :execrows
UPDATE storage_cleanup_items SET state='claimed',last_error='',updated_at=now()
WHERE id=sqlc.arg(id) AND state IN ('pending','retry');

-- name: StorageCleanupMarkDeletionClaimed :exec
UPDATE storage_deletions SET status='purging' WHERE id=sqlc.arg(id);

-- name: StorageDeleteEmptyChannel :execrows
DELETE FROM channels
WHERE channels.id = sqlc.arg(id)
  AND NOT EXISTS (SELECT 1 FROM videos v WHERE v.channel_row_id = channels.id);
