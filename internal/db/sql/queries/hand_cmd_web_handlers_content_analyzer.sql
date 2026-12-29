-- Queries moved out of cmd/web/handlers/content/analyzer.go.
-- The SQL text matches the previous Go statement.

-- source: analyzerSelectSQL
-- name: AnalyzerSelect :one
SELECT COALESCE(file_count, 0)::bigint,
       COALESCE(catalog_count, 0)::bigint,
       COALESCE(transcript_count, 0)::bigint,
       COALESCE(chat_video_count, 0)::bigint,
       COALESCE(coverage_sum, 0)::float8,
       COALESCE(coverage_n, 0)::bigint,
       COALESCE(avail_public, 0)::bigint,
       COALESCE(avail_unlisted, 0)::bigint,
       COALESCE(avail_members_only, 0)::bigint,
       COALESCE(avail_private, 0)::bigint,
       COALESCE(avail_deleted, 0)::bigint,
       COALESCE(avail_missing, 0)::bigint,
       COALESCE(avail_unknown, 0)::bigint,
       refreshed_at,
       autopsy,
       uploads_by_month,
       dirty_at
FROM channel_analyzer
WHERE channel_id = $1;

-- source: analyzerEnsureSQL
-- name: AnalyzerEnsure :exec
INSERT INTO channel_analyzer (channel_id, dirty_at)
VALUES ($1, NOW())
ON CONFLICT (channel_id) DO UPDATE SET dirty_at = COALESCE(channel_analyzer.dirty_at, NOW());

-- source: analyzerWeeksSQL
-- name: AnalyzerWeeks :many
SELECT week_start,
       video_count::bigint,
       view_sum::bigint,
       like_sum::bigint,
       comment_sum::bigint
FROM channel_count_weeks
WHERE channel_id = $1
ORDER BY week_start;

-- source: analyzerKeepSQL
-- name: AnalyzerKeep :exec
INSERT INTO watched_channels (created_by, url, label, cron_schedule, backfill, next_scan_at, channel_id, capture)
VALUES ($1,$2,$3,$4,false,NOW(),$5,'catalog')
ON CONFLICT (created_by, url) DO UPDATE SET capture='catalog', enabled=true;
