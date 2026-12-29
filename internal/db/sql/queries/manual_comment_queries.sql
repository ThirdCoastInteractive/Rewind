-- EnqueueManualCommentFetch only queues an explicit request for one existing video.
-- name: EnqueueManualCommentFetch :one
INSERT INTO download_jobs(url,archived_by,status,kind,video_id,dedupe_key)
SELECT v.src,sqlc.arg(archived_by),'queued',sqlc.arg(kind)::text,v.id,
 'manual-discussion:'||sqlc.arg(kind)::text||':'||v.id::text
FROM videos v WHERE v.id=sqlc.arg(video_id)
ON CONFLICT (dedupe_key) WHERE dedupe_key IS NOT NULL AND status IN ('queued','processing')
DO UPDATE SET dedupe_key=EXCLUDED.dedupe_key
RETURNING *;
