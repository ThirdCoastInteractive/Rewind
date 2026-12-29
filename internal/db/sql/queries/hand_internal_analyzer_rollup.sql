-- Queries moved out of internal/analyzer/rollup.go.
-- The SQL text matches the previous Go statement.

-- source: claimDirtyChannelSQL
-- name: ClaimDirtyChannel :one
UPDATE channel_analyzer
SET dirty_at = NULL
WHERE channel_id = (
    SELECT channel_id
    FROM channel_analyzer
    WHERE dirty_at IS NOT NULL
    ORDER BY dirty_at ASC
    LIMIT 1
    FOR UPDATE SKIP LOCKED
)
RETURNING channel_id;

-- source: channelVideosSQL
-- name: ChannelVideos :many
SELECT format, media, view_count, like_count, comment_count, duration_seconds, availability, transcript_coverage, upload_date
FROM videos
WHERE channel_row_id = $1;

-- source: transcriptCountSQL
-- name: TranscriptCount :one
SELECT count(*)::bigint,
       count(*) FILTER (WHERE v.subtitle_state IN ('automatic', 'manual'))::bigint,
       count(*) FILTER (WHERE v.subtitle_state NOT IN ('automatic', 'manual'))::bigint
FROM videos v
WHERE v.channel_row_id = $1
  AND EXISTS (SELECT 1 FROM video_transcripts t WHERE t.video_id = v.id);

-- source: chatVideoCountSQL
-- name: ChatVideoCount :one
SELECT count(*)
FROM videos v
WHERE v.channel_row_id = $1
  AND EXISTS (
    SELECT 1 FROM video_comments c
    WHERE c.video_id = v.id
      AND c.source IN ('youtube.com/live_chat', 'kick.com/live_chat', 'twitch.tv/live_chat')
  );

-- source: upsertAnalyzerSQL
-- name: UpsertAnalyzer :exec
INSERT INTO channel_analyzer (
    channel_id,
    file_count, catalog_count, transcript_count, chat_video_count,
    coverage_sum, coverage_n,
    avail_public, avail_unlisted, avail_members_only, avail_private,
    avail_deleted, avail_missing, avail_unknown,
    uploads_by_month, autopsy, refreshed_at
) VALUES (
    $1,
    $2, $3, $4, $5,
    $6, $7,
    $8, $9, $10, $11,
    $12, $13, $14,
    $15::jsonb, $16::jsonb, NOW()
)
ON CONFLICT (channel_id) DO UPDATE SET
    file_count = EXCLUDED.file_count,
    catalog_count = EXCLUDED.catalog_count,
    transcript_count = EXCLUDED.transcript_count,
    chat_video_count = EXCLUDED.chat_video_count,
    coverage_sum = EXCLUDED.coverage_sum,
    coverage_n = EXCLUDED.coverage_n,
    avail_public = EXCLUDED.avail_public,
    avail_unlisted = EXCLUDED.avail_unlisted,
    avail_members_only = EXCLUDED.avail_members_only,
    avail_private = EXCLUDED.avail_private,
    avail_deleted = EXCLUDED.avail_deleted,
    avail_missing = EXCLUDED.avail_missing,
    avail_unknown = EXCLUDED.avail_unknown,
    uploads_by_month = EXCLUDED.uploads_by_month,
    autopsy = EXCLUDED.autopsy,
    refreshed_at = NOW();

-- source: upsertWeekSQL
-- name: UpsertWeek :exec
INSERT INTO channel_count_weeks (
    channel_id, week_start, video_count, view_sum, like_sum, comment_sum
) VALUES (
    $1, $2::date, $3, $4, $5, $6
)
ON CONFLICT (channel_id, week_start) DO UPDATE SET
    video_count = EXCLUDED.video_count,
    view_sum = EXCLUDED.view_sum,
    like_sum = EXCLUDED.like_sum,
    comment_sum = EXCLUDED.comment_sum;

-- source: rearmDirtySQL
-- name: RearmDirty :exec
UPDATE channel_analyzer
SET dirty_at = NOW(),
    uploads_by_month = jsonb_set(COALESCE(uploads_by_month, '{}'::jsonb), '{_count_job}', $2::jsonb, true)
WHERE channel_id = $1 AND dirty_at IS NULL;
