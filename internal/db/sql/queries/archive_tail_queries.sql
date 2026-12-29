-- Only inspect completed, unheld X broadcasts. Avoid repeatedly probing a
-- healthy file unless its identity or the reported replay duration changes.
-- name: NextArchiveTail :one
SELECT v.id, v.src::text AS url, v.video_path::text AS path,
       v.file_hash::text AS digest, v.file_size::bigint AS bytes,
       COALESCE(v.info->>'duration','')::text AS expected,
       COALESCE(v.info->>'format_id','')::text AS rendition,
       v.assets_status->'_archive_tail' AS previous
FROM videos v
WHERE v.deleted_at IS NULL AND v.storage_purge_claimed_at IS NULL AND NOT v.ingest_open
  AND v.src ~ '^https://(www\.)?(x|twitter)\.com/i/broadcasts/[A-Za-z0-9]+$'
  AND v.file_hash ~ '^[0-9a-f]{64}$' AND v.file_size > 0 AND v.video_path LIKE '%.video.mp4'
  AND COALESCE(v.automation_hold->'kinds','[]'::jsonb) = '[]'::jsonb
  AND NOT EXISTS (SELECT 1 FROM download_jobs d WHERE (d.video_id=v.id OR d.url=v.src)
                  AND d.status IN ('processing','queued','cancelled'))
  AND NOT EXISTS (SELECT 1 FROM ingest_jobs i WHERE i.video_id=v.id AND i.status IN ('processing','queued'))
  AND (v.assets_status->'_archive_tail'->>'digest' IS DISTINCT FROM v.file_hash
       OR v.assets_status->'_archive_tail'->>'expected' IS DISTINCT FROM COALESCE(v.info->>'duration','')
       OR (v.assets_status->'_archive_tail'->>'state' = 'retry'
           AND v.assets_status->'_archive_tail'->>'after' <= to_char(now() AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS"Z"')))
ORDER BY v.created_at DESC LIMIT 1;

-- name: LockArchiveTail :one
SELECT v.id FROM videos v
WHERE v.id=sqlc.arg(id) AND v.src=sqlc.arg(url) AND v.video_path=sqlc.arg(path)::text
  AND v.file_hash=sqlc.arg(digest)::text AND v.file_size=sqlc.arg(bytes)::bigint
  AND v.deleted_at IS NULL AND v.storage_purge_claimed_at IS NULL AND NOT v.ingest_open
  AND COALESCE(v.automation_hold->'kinds','[]'::jsonb) = '[]'::jsonb
  AND NOT EXISTS (SELECT 1 FROM download_jobs d WHERE (d.video_id=v.id OR d.url=v.src)
                  AND d.status IN ('processing','queued','cancelled'))
  AND NOT EXISTS (SELECT 1 FROM ingest_jobs i WHERE i.video_id=v.id AND i.status IN ('processing','queued'))
  AND NOT EXISTS (SELECT 1 FROM ml_jobs j WHERE j.video_id=v.id AND j.status='processing')
  AND NOT EXISTS (SELECT 1 FROM stitch_jobs s WHERE s.status IN ('queued','processing')
                  AND s.document_snapshot::text LIKE '%' || v.id::text || '%')
FOR UPDATE OF v;

-- name: PublishArchiveTail :execrows
UPDATE videos SET duration_seconds=ceil(sqlc.arg(seconds)::double precision)::integer,
    playable_through=sqlc.arg(seconds)::double precision,
    file_hash=sqlc.arg(digest)::text,file_size=sqlc.arg(bytes)::bigint,
    probe_data=sqlc.arg(probe)::jsonb, updated_at=now(),
    assets_status=COALESCE(assets_status,'{}'::jsonb) ||
      '{"file_hash":true,"faststart":true,"seek":false,"waveform":false}'::jsonb ||
      jsonb_build_object('_archive_tail',sqlc.arg(marker)::jsonb)
WHERE id=sqlc.arg(id);
