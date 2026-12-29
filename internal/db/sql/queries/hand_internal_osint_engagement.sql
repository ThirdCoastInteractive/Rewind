-- Queries moved out of internal/osint/engagement.go.
-- The SQL text matches the previous Go statement.

-- source: inline:LoadChannelEngagement
-- name: EngagementLoadChannelEngagement :one
SELECT uploader FROM videos
WHERE channel_row_id = $1 AND btrim(uploader) <> ''
LIMIT 1;

-- source: inline:LoadChannelEngagement
-- name: EngagementLoadChannelEngagement2 :one
SELECT videos, videos_commented, views_commented, platform_comments,
       harvested_comments, campaign_comments, sock_comments, organic_comments,
       unique_commenters, unique_organic, sock_commenters
FROM channel_engagement
WHERE uploader = $1;
