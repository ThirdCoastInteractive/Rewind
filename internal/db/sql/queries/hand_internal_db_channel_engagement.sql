-- Queries moved out of internal/db/channel_engagement.go.
-- The SQL text matches the previous Go statement.

-- source: inline:RefreshChannelEngagementForVideo
-- name: ChannelEngagementRefreshChannelEngagementForVideo :exec
WITH src AS (
    SELECT uploader FROM videos WHERE videos.id = $1 AND btrim(uploader) <> ''
),
stats AS (
    SELECT v.uploader,
           COUNT(*)::bigint AS videos,
           COUNT(*) FILTER (WHERE v.comment_count > 0)::bigint AS videos_commented,
           COALESCE(SUM(v.view_count) FILTER (WHERE v.comment_count > 0), 0)::bigint AS views_commented,
           COALESCE(SUM(v.comment_count), 0)::bigint AS harvested
    FROM videos v
    JOIN src ON src.uploader = v.uploader
    GROUP BY v.uploader
)
INSERT INTO channel_engagement (
    uploader, videos, videos_commented, views_commented, platform_comments,
    harvested_comments, organic_comments, refreshed_at
)
SELECT uploader, videos, videos_commented, views_commented, harvested, harvested, harvested, TIMESTAMPTZ 'epoch'
FROM stats
ON CONFLICT (uploader) DO UPDATE SET
    videos = EXCLUDED.videos,
    videos_commented = EXCLUDED.videos_commented,
    views_commented = EXCLUDED.views_commented,
    platform_comments = EXCLUDED.platform_comments,
    harvested_comments = EXCLUDED.harvested_comments,
    refreshed_at = TIMESTAMPTZ 'epoch';

-- source: inline:RefreshOldestChannelEngagement
-- name: ChannelEngagementRefreshOldestChannelEngagement :one
SELECT refresh_channel_engagement(uploader)
FROM (
    SELECT uploader
    FROM channel_engagement
    WHERE harvested_comments > 0
      AND refreshed_at = TIMESTAMPTZ 'epoch'
    ORDER BY refreshed_at ASC, harvested_comments DESC
    LIMIT $1
) stale
WHERE pg_try_advisory_xact_lock(hashtextextended(uploader, 76601));
