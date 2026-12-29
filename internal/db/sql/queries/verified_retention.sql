-- Discovery only. Check live owner status and disk identity before locking.
-- name: ListUploadRetentionCandidates :many
SELECT j.id,j.file_path,u.youtube_video_id,u.readback_account_id,
       u.file_size_bytes::bigint AS bytes,u.file_modified_at_ns::bigint AS mtime
FROM stitch_jobs j JOIN youtube_uploads u ON u.export_kind='stitch' AND u.export_id=j.id
WHERE j.status='ready' AND j.render_kind='export' AND j.file_path<>''
  AND j.superseded_at IS NULL AND j.file_deleted_at IS NULL
  AND coalesce(j.hold_reason,'')='' AND coalesce(j.retention_reason,'')=''
  AND u.status='uploaded' AND u.deleted_at IS NULL AND u.file_deleted_at IS NULL
  AND u.uploaded_at < now()-interval '14 days' AND u.youtube_video_id<>''
  AND u.file_size_bytes>0 AND u.file_modified_at_ns>0 AND j.size_bytes=u.file_size_bytes
  AND (u.scheduled_publish_at IS NULL OR u.scheduled_publish_at<=now())
ORDER BY j.id;

-- Use the same lock as nested render source validation. Skip busy exports.
-- name: LockUploadRetentionSources :many
SELECT s.id::uuid AS id FROM (SELECT unnest(sqlc.arg(ids)::uuid[]) AS id ORDER BY 1) s
WHERE pg_try_advisory_xact_lock(hashtextextended('stitch-export:'||s.id::text,0));

-- Read the document index in the same transaction as the export locks.
-- name: ReferencedUploadExports :many
WITH missing_jobs AS MATERIALIZED (
    SELECT j.id FROM stitch_jobs j
    WHERE NOT EXISTS (SELECT 1 FROM stitch_job_document_refs r WHERE r.job_id = j.id)
    ORDER BY j.id
), missing_projects AS MATERIALIZED (
    SELECT p.id FROM stitch_projects p
    WHERE NOT EXISTS (SELECT 1 FROM stitch_project_document_refs r WHERE r.project_id = p.id)
    ORDER BY p.id
), refs AS (
    SELECT job_id AS owner_id, unnest(ids) AS ref_id
    FROM stitch_job_document_refs WHERE ids && sqlc.arg(ids)::uuid[]
    UNION ALL
    SELECT NULL::uuid, unnest(ids)
    FROM stitch_project_document_refs WHERE ids && sqlc.arg(ids)::uuid[]
    UNION ALL
    -- A missing index row must never count as proof that a file is unused.
    SELECT j.id, unnest(stitch_document_ids(concat(j.document_snapshot::text, j.segments::text)))
    FROM missing_jobs m JOIN stitch_jobs j ON j.id = m.id
    UNION ALL
    SELECT NULL::uuid, unnest(stitch_document_ids(concat(p.document::text, p.segments::text,
        p.undo_stack::text, p.redo_stack::text, p.legacy_snapshot::text)))
    FROM missing_projects m JOIN stitch_projects p ON p.id = m.id
)
SELECT DISTINCT ref_id::uuid AS ref_id FROM refs
WHERE ref_id = ANY(sqlc.arg(ids)::uuid[]) AND owner_id IS DISTINCT FROM ref_id;

-- Recheck the mutable fields after the remote read, in the source lock transaction.
-- name: LockVerifiedUploads :many
SELECT j.id,j.file_path,u.youtube_video_id,u.readback_account_id,
       u.file_size_bytes::bigint AS bytes,u.file_modified_at_ns::bigint AS mtime
FROM stitch_jobs j JOIN youtube_uploads u ON u.export_kind='stitch' AND u.export_id=j.id
WHERE j.id=ANY(sqlc.arg(ids)::uuid[])
  AND j.status='ready' AND j.render_kind='export' AND j.file_path<>''
  AND j.superseded_at IS NULL AND j.file_deleted_at IS NULL
  AND coalesce(j.hold_reason,'')='' AND coalesce(j.retention_reason,'')=''
  AND u.status='uploaded' AND u.deleted_at IS NULL AND u.file_deleted_at IS NULL
  AND u.uploaded_at < now()-interval '14 days' AND u.youtube_video_id<>''
  AND u.file_size_bytes>0 AND u.file_modified_at_ns>0 AND j.size_bytes=u.file_size_bytes
  AND (u.scheduled_publish_at IS NULL OR u.scheduled_publish_at<=now())
  AND NOT EXISTS (SELECT 1 FROM calendar_items c WHERE c.auto_publish_export_id=j.id)
  -- Build the sets once instead of rescanning the library for each export.
  AND j.file_path NOT IN (SELECT s.file_path FROM stitch_jobs s WHERE s.file_path<>'' GROUP BY s.file_path HAVING count(*)>1)
  AND j.id NOT IN (SELECT s.depends_on FROM stitch_jobs s WHERE s.depends_on IS NOT NULL)
  AND j.file_path NOT IN (SELECT c.file_path FROM clip_exports c WHERE c.file_path IS NOT NULL)
  AND j.file_path NOT IN (SELECT v.video_path FROM videos v WHERE v.video_path IS NOT NULL)
ORDER BY j.id FOR UPDATE OF j,u SKIP LOCKED;

-- name: RetireVerifiedUpload :execrows
WITH retired AS (
 UPDATE stitch_jobs SET file_path='',size_bytes=0,file_deleted_at=now(),updated_at=now(),
   retention_reason='verified public YouTube upload retained for 14 days'
 WHERE id=sqlc.arg(id) AND status='ready' AND file_deleted_at IS NULL
 RETURNING id
)
UPDATE youtube_uploads u SET file_deleted_at=now(),processing_status='succeeded',updated_at=now()
FROM retired WHERE u.export_kind='stitch' AND u.export_id=retired.id AND u.status='uploaded';

-- name: VerifiedRemovalState :one
SELECT j.file_path,u.youtube_video_id,coalesce(j.file_deleted_at IS NOT NULL AND u.file_deleted_at IS NOT NULL
 AND j.retention_reason='verified public YouTube upload retained for 14 days',false)::boolean AS retired,
 u.file_size_bytes::bigint AS bytes,u.file_modified_at_ns::bigint AS mtime
FROM stitch_jobs j JOIN youtube_uploads u ON u.export_id=j.id AND u.export_kind='stitch'
WHERE j.id=sqlc.arg(id) FOR UPDATE OF j,u;
