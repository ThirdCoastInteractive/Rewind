-- Queries moved out of internal/analyzer/mirrors.go.
-- The SQL text matches the previous Go statement.

-- source: PickTranscriptSQL
-- name: PickTranscript :one
SELECT v.id, v.channel_row_id, t.text
FROM videos v
JOIN video_transcripts t ON t.video_id = v.id
JOIN channel_analyzer a ON a.channel_id = v.channel_row_id
LEFT JOIN transcript_mirrors tm ON tm.video_id = v.id
WHERE tm.video_id IS NULL OR tm.text_hash IS DISTINCT FROM md5(t.text)
ORDER BY v.upload_date DESC NULLS LAST
LIMIT 1;

-- source: clustersForChannelSQL
-- name: ClustersForChannel :many
WITH mine AS (
    SELECT DISTINCT cluster_id
    FROM transcript_mirrors
    WHERE transcript_mirrors.channel_id = $1
)
SELECT tm.cluster_id,
       v.id,
       v.title,
       COALESCE(ch.uploader, ''),
       tm.canonical,
       tm.offset_seconds,
       v.media,
       v.src
FROM mine
JOIN transcript_mirrors tm ON tm.cluster_id = mine.cluster_id
JOIN videos v ON v.id = tm.video_id
LEFT JOIN channels ch ON ch.id = tm.channel_id
ORDER BY tm.cluster_id, tm.canonical DESC, v.title;

-- source: inline:Related
-- name: MirrorsRelated :one
SELECT creator_id FROM channels WHERE id = $1;

-- source: inline:Related
-- name: MirrorsRelated2 :many
SELECT tm.video_id, tm.cluster_id, tm.simhash
FROM transcript_mirrors tm
LEFT JOIN channels c ON c.id = tm.channel_id
WHERE tm.video_id = $1
   OR (
    ($2::uuid IS NOT NULL AND c.creator_id = $2::uuid)
    OR ($2::uuid IS NULL AND tm.channel_id = $3)
   )
ORDER BY tm.cluster_id;

-- source: inline:Existing
-- name: MirrorsExisting :one
SELECT cluster_id, canonical FROM transcript_mirrors WHERE video_id = $1;

-- source: inline:Commit
-- name: MirrorsCommit :one
SELECT cluster_id, canonical FROM transcript_mirrors WHERE video_id = $1;

-- source: inline:Commit
-- name: MirrorsCommit2 :one
INSERT INTO transcript_mirror_clusters DEFAULT VALUES RETURNING id;

-- source: inline:Commit
-- name: MirrorsCommit3 :exec
INSERT INTO transcript_mirrors (video_id, cluster_id, channel_id, canonical, simhash, text_hash)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (video_id) DO UPDATE SET
    cluster_id = EXCLUDED.cluster_id,
    channel_id = EXCLUDED.channel_id,
    canonical = EXCLUDED.canonical,
    simhash = EXCLUDED.simhash,
    text_hash = EXCLUDED.text_hash,
    updated_at = now();

-- source: inline:Commit
-- name: MirrorsCommit4 :exec
UPDATE transcript_mirrors
SET canonical = true, updated_at = now()
WHERE video_id = (
    SELECT video_id FROM transcript_mirrors
    WHERE transcript_mirrors.cluster_id = $1
    ORDER BY updated_at
    LIMIT 1
)
AND transcript_mirrors.cluster_id = $1
AND NOT EXISTS (
    SELECT 1 FROM transcript_mirrors t2
    WHERE t2.cluster_id = $1 AND t2.canonical
);

-- source: inline:Commit
-- name: MirrorsCommit5 :exec
DELETE FROM transcript_mirror_clusters
WHERE id = $1
  AND NOT EXISTS (SELECT 1 FROM transcript_mirrors WHERE cluster_id = $1);
