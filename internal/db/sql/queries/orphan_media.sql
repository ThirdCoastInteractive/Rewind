-- name: ListArchiveMediaPaths :many
SELECT video_path::text FROM videos WHERE video_path IS NOT NULL AND video_path <> '';

-- name: ListOrphanMediaImports :many
SELECT o.path, o.size_bytes, o.modified_ns FROM orphan_media_imports o
JOIN ingest_jobs j ON j.id = o.ingest_job_id
WHERE j.status IN ('queued', 'processing', 'succeeded');

-- name: SaveOrphanMediaImport :exec
INSERT INTO orphan_media_imports(path,size_bytes,modified_ns,ingest_job_id)
VALUES(sqlc.arg(path),sqlc.arg(size_bytes),sqlc.arg(modified_ns),sqlc.arg(ingest_job_id))
ON CONFLICT(path) DO UPDATE SET size_bytes=EXCLUDED.size_bytes, modified_ns=EXCLUDED.modified_ns, ingest_job_id=EXCLUDED.ingest_job_id;
