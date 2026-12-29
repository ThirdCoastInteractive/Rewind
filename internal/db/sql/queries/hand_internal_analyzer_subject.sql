-- Queries moved out of internal/analyzer/subject.go.
-- The SQL text matches the previous Go statement.

-- source: CreatorChannelIDsSQL
-- name: CreatorChannelIDs :many
SELECT c.id
FROM channels c
WHERE c.creator_id = (SELECT creator_id FROM channels WHERE channels.id = $1)
  AND c.creator_id IS NOT NULL;

-- source: WindowsForVideosSQL
-- name: WindowsForVideos :many
SELECT cw.video_id, v.title, cw.title, cw.summary, cw.start_ts
FROM context_windows cw
JOIN videos v ON v.id = cw.video_id
WHERE cw.video_id = ANY($1::uuid[])
  AND cw.stale = FALSE
  AND cw.kind = 'window'
ORDER BY cw.video_id, cw.start_ts;
