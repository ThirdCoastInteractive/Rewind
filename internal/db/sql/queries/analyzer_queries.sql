-- ListAnalyzerRollups reads stored rows for a creator's channels.
-- It does not scan videos, transcripts, or comments.
-- name: ListAnalyzerRollups :many
SELECT
    channel_id,
    file_count,
    catalog_count,
    transcript_count,
    chat_video_count,
    coverage_sum,
    coverage_n,
    avail_public,
    avail_unlisted,
    avail_members_only,
    avail_private,
    avail_deleted,
    avail_missing,
    avail_unknown,
    refreshed_at,
    autopsy,
    uploads_by_month,
    dirty_at
FROM channel_analyzer
WHERE channel_id = ANY(sqlc.arg(channel_ids)::uuid[]);

-- ListAnalyzerWeeks reads stored week sums for those channels.
-- name: ListAnalyzerWeeks :many
SELECT channel_id, week_start, video_count, view_sum, like_sum, comment_sum
FROM channel_count_weeks
WHERE channel_id = ANY(sqlc.arg(channel_ids)::uuid[])
ORDER BY week_start;

-- MarkAnalyzerDirty inserts a row if Analyze has never run, and marks it dirty.
-- name: MarkAnalyzerDirty :exec
INSERT INTO channel_analyzer (channel_id, dirty_at)
SELECT id, NOW()
FROM unnest(sqlc.arg(channel_ids)::uuid[]) AS id
ON CONFLICT (channel_id) DO UPDATE
SET dirty_at = COALESCE(channel_analyzer.dirty_at, NOW());

-- ListCreatorMirrorClusters lists duplicate transcripts that touch these channels.
-- name: ListCreatorMirrorClusters :many
WITH mine AS (
    SELECT DISTINCT cluster_id
    FROM transcript_mirrors
    WHERE channel_id = ANY(sqlc.arg(channel_ids)::uuid[])
)
SELECT
    tm.cluster_id,
    v.id AS video_id,
    COALESCE(v.title, '') AS title,
    COALESCE(ch.uploader, '') AS uploader,
    tm.canonical,
    tm.offset_seconds,
    COALESCE(v.media, '') AS media,
    COALESCE(v.src, '') AS src
FROM mine
JOIN transcript_mirrors tm ON tm.cluster_id = mine.cluster_id
JOIN videos v ON v.id = tm.video_id
LEFT JOIN channels ch ON ch.id = tm.channel_id
ORDER BY tm.cluster_id, tm.canonical DESC, v.title;

-- ListVideoUploaders names the channel on a search hit.
-- name: ListVideoUploaders :many
SELECT v.id, COALESCE(ch.uploader, '') AS uploader
FROM videos v
LEFT JOIN channels ch ON ch.id = v.channel_row_id
WHERE v.id = ANY(sqlc.arg(video_ids)::uuid[]);

-- ClearAnalyzerDirty drops the dirty mark after a successful in-request refresh.
-- name: ClearAnalyzerDirty :exec
UPDATE channel_analyzer
SET dirty_at = NULL
WHERE channel_id = ANY(sqlc.arg(channel_ids)::uuid[]);
