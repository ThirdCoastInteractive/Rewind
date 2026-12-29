-- name: SaveUserVideo :exec
INSERT INTO user_videos(user_id,video_id) VALUES(sqlc.arg(user_id),sqlc.arg(video_id))
ON CONFLICT(user_id,video_id) DO UPDATE SET saved_at=clock_timestamp(),removed_at=NULL;

-- A tombstone prevents old pending intents and repairs from resurrecting Mine.
-- name: RemoveUserVideo :exec
INSERT INTO user_videos(user_id,video_id,removed_at)
VALUES(sqlc.arg(user_id),sqlc.arg(video_id),clock_timestamp())
ON CONFLICT(user_id,video_id) DO UPDATE SET removed_at=clock_timestamp();

-- Lock before insertion (not only in the trigger): completion and child insert
-- must not observe a concurrent request's uncommitted snapshot.
-- name: RecordUserDownloadRequest :exec
WITH locked AS (SELECT id FROM download_jobs WHERE id=sqlc.arg(download_job_id) FOR UPDATE)
INSERT INTO user_download_requests(user_id,download_job_id,tenant_id)
SELECT sqlc.arg(user_id),id,sqlc.arg(tenant_id) FROM locked
ON CONFLICT(user_id,download_job_id) DO UPDATE SET requested_at=clock_timestamp(),tenant_id=EXCLUDED.tenant_id;

-- name: IsUserVideoSaved :one
SELECT EXISTS(SELECT 1 FROM user_videos WHERE user_id=sqlc.arg(user_id)
AND video_id=sqlc.arg(video_id) AND removed_at IS NULL)::boolean;
