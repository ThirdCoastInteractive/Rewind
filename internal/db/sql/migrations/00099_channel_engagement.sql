-- +goose NO TRANSACTION

-- +goose Up

-- Channel pages were aggregating every harvested comment, campaign membership,
-- and sock flag on each request. Store the rollup and refresh it when comments
-- are ingested or OSINT maintenance runs.

CREATE TABLE IF NOT EXISTS channel_engagement (
    uploader TEXT PRIMARY KEY,
    videos BIGINT NOT NULL DEFAULT 0,
    videos_commented BIGINT NOT NULL DEFAULT 0,
    views_commented BIGINT NOT NULL DEFAULT 0,
    platform_comments BIGINT NOT NULL DEFAULT 0,
    harvested_comments BIGINT NOT NULL DEFAULT 0,
    campaign_comments BIGINT NOT NULL DEFAULT 0,
    sock_comments BIGINT NOT NULL DEFAULT 0,
    organic_comments BIGINT NOT NULL DEFAULT 0,
    unique_commenters BIGINT NOT NULL DEFAULT 0,
    unique_organic BIGINT NOT NULL DEFAULT 0,
    sock_commenters BIGINT NOT NULL DEFAULT 0,
    refreshed_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Index-only counts. The comment heap carries raw JSON and must not be read
-- just to total a channel.
CREATE INDEX CONCURRENTLY IF NOT EXISTS video_comments_engagement_idx
    ON video_comments (video_id) INCLUDE (id, commenter_id);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION refresh_channel_engagement(p_uploader text)
RETURNS void
LANGUAGE plpgsql
AS $$
DECLARE
    v_videos bigint := 0;
    v_videos_commented bigint := 0;
    v_views_commented bigint := 0;
    v_harvested bigint := 0;
    v_campaign bigint := 0;
    v_sock bigint := 0;
    v_organic bigint := 0;
    v_unique bigint := 0;
    v_unique_organic bigint := 0;
    v_sock_commenters bigint := 0;
BEGIN
    IF p_uploader IS NULL OR btrim(p_uploader) = '' THEN
        RETURN;
    END IF;

    SELECT
        COUNT(*),
        COUNT(*) FILTER (WHERE comment_count > 0),
        COALESCE(SUM(view_count) FILTER (WHERE comment_count > 0), 0),
        COALESCE(SUM(comment_count), 0)
    INTO v_videos, v_videos_commented, v_views_commented, v_harvested
    FROM videos
    WHERE uploader = p_uploader;

    IF v_harvested > 0 THEN
        WITH flagged AS (
            SELECT DISTINCT commenter_id
            FROM osint_flags
            WHERE dismissed_at IS NULL
              AND kind = 'sock_suggest'
              AND commenter_id IS NOT NULL
        )
        SELECT
            COUNT(*) FILTER (WHERE cm.comment_id IS NOT NULL),
            COUNT(*) FILTER (WHERE f.commenter_id IS NOT NULL),
            COUNT(*) FILTER (WHERE cm.comment_id IS NULL AND f.commenter_id IS NULL),
            COUNT(DISTINCT vc.commenter_id) FILTER (WHERE vc.commenter_id IS NOT NULL),
            COUNT(DISTINCT vc.commenter_id) FILTER (
                WHERE vc.commenter_id IS NOT NULL AND cm.comment_id IS NULL AND f.commenter_id IS NULL
            ),
            COUNT(DISTINCT vc.commenter_id) FILTER (WHERE vc.commenter_id IS NOT NULL AND f.commenter_id IS NOT NULL)
        INTO v_campaign, v_sock, v_organic, v_unique, v_unique_organic, v_sock_commenters
        FROM videos v
        JOIN video_comments vc ON vc.video_id = v.id
        LEFT JOIN campaign_members cm ON cm.comment_id = vc.id
        LEFT JOIN flagged f ON f.commenter_id = vc.commenter_id
        WHERE v.uploader = p_uploader;
    END IF;

    INSERT INTO channel_engagement (
        uploader, videos, videos_commented, views_commented, platform_comments,
        harvested_comments, campaign_comments, sock_comments, organic_comments,
        unique_commenters, unique_organic, sock_commenters, refreshed_at
    ) VALUES (
        p_uploader, v_videos, v_videos_commented, v_views_commented, v_harvested,
        v_harvested, v_campaign, v_sock, v_organic,
        v_unique, v_unique_organic, v_sock_commenters, NOW()
    )
    ON CONFLICT (uploader) DO UPDATE SET
        videos = EXCLUDED.videos,
        videos_commented = EXCLUDED.videos_commented,
        views_commented = EXCLUDED.views_commented,
        platform_comments = EXCLUDED.platform_comments,
        harvested_comments = EXCLUDED.harvested_comments,
        campaign_comments = EXCLUDED.campaign_comments,
        sock_comments = EXCLUDED.sock_comments,
        organic_comments = EXCLUDED.organic_comments,
        unique_commenters = EXCLUDED.unique_commenters,
        unique_organic = EXCLUDED.unique_organic,
        sock_commenters = EXCLUDED.sock_commenters,
        refreshed_at = NOW();
END;
$$;
-- +goose StatementEnd

-- Library totals are cheap. Comment analysis is filled by refresh_channel_engagement
-- from ingest and OSINT maintenance; do not scan video_comments during boot.
INSERT INTO channel_engagement (
    uploader, videos, videos_commented, views_commented, platform_comments,
    harvested_comments, organic_comments, refreshed_at
)
SELECT
    uploader,
    COUNT(*),
    COUNT(*) FILTER (WHERE comment_count > 0),
    COALESCE(SUM(view_count) FILTER (WHERE comment_count > 0), 0),
    COALESCE(SUM(comment_count), 0),
    COALESCE(SUM(comment_count), 0),
    COALESCE(SUM(comment_count), 0),
    NOW()
FROM videos
WHERE btrim(uploader) <> ''
GROUP BY uploader
ON CONFLICT (uploader) DO NOTHING;

-- +goose Down

DROP FUNCTION IF EXISTS refresh_channel_engagement(text);
DROP TABLE IF EXISTS channel_engagement;
DROP INDEX CONCURRENTLY IF EXISTS video_comments_engagement_idx;
