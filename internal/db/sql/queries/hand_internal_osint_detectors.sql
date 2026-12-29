-- Queries moved out of internal/osint/detectors.go.
-- The SQL text matches the previous Go statement.

-- source: inline:fillMissingSimhashes
-- name: DetectorsFillMissingSimhashes :many
SELECT vc.id, vc.text, cs.simhash
FROM comment_scores cs
JOIN video_comments vc ON vc.id = cs.comment_id
WHERE cs.simhash IS NULL AND vc.text IS NOT NULL AND length(vc.text) > 0
ORDER BY cs.scored_at DESC NULLS LAST
LIMIT $1;

-- source: inline:refreshCommenterStyles
-- name: DetectorsRefreshCommenterStyles :many
WITH need AS (
  SELECT id, style_features, style_n
  FROM commenters
  WHERE style_n < $1
  ORDER BY last_seen DESC NULLS LAST
  LIMIT $2
)
SELECT n.id, n.style_features, n.style_n,
       ARRAY(
         SELECT vc.text
         FROM video_comments vc
         WHERE vc.commenter_id = n.id
           AND vc.text IS NOT NULL
           AND length(vc.text) > 0
         ORDER BY vc.published_at DESC NULLS LAST
         LIMIT $3
       )
FROM need n;

-- source: inline:detectCopyPasteCampaigns
-- name: DetectorsDetectCopyPasteCampaigns :many
SELECT vc.id, vc.video_id, vc.commenter_id, vc.text, vc.published_at, cs.simhash
FROM comment_scores cs
JOIN video_comments vc ON vc.id = cs.comment_id
WHERE cs.simhash IS NOT NULL
  AND vc.commenter_id IS NOT NULL
  AND length(COALESCE(vc.text, '')) >= $1
ORDER BY cs.scored_at DESC NULLS LAST
LIMIT $2;

-- source: inline:detectRaids
-- name: DetectorsDetectRaids :many
SELECT video_id
FROM video_comments
WHERE published_at > NOW() - $1::interval
  AND commenter_id IS NOT NULL
GROUP BY video_id
ORDER BY max(published_at) DESC
LIMIT $2;

-- source: inline:detectRaidForVideo
-- name: DetectorsDetectRaidForVideo :many
SELECT vc.id, vc.published_at, vc.commenter_id, c.first_seen
FROM video_comments vc
JOIN commenters c ON c.id = vc.commenter_id
WHERE vc.video_id = $1 AND vc.published_at IS NOT NULL AND vc.commenter_id IS NOT NULL
ORDER BY vc.published_at;

-- source: inline:detectNewcomers
-- name: DetectorsDetectNewcomers :many
WITH newcomers AS (
  SELECT id, comment_count
  FROM commenters
  WHERE comment_count <= 3
  ORDER BY last_seen DESC NULLS LAST
  LIMIT $1
),
raiders AS (
  SELECT DISTINCT cm.commenter_id
  FROM osint_flags f
  JOIN campaign_members cm ON cm.campaign_id = f.campaign_id
  WHERE f.kind = 'raid' AND f.dismissed_at IS NULL AND cm.commenter_id IS NOT NULL
)
SELECT n.id, n.comment_count,
       COALESCE((
         SELECT avg(cs.toxicity)
         FROM video_comments vc
         JOIN comment_scores cs ON cs.comment_id = vc.id
         WHERE vc.commenter_id = n.id AND cs.toxicity IS NOT NULL
       ), 0),
       EXISTS(SELECT 1 FROM raiders r WHERE r.commenter_id = n.id)
FROM newcomers n;

-- source: inline:detectToxicityBursts
-- sqlc cannot see a LATERAL aggregate alias in WHERE, HAVING, or ORDER BY
-- when that LATERAL reads a nested LIMIT. One jsonb row keeps a single scan.
-- name: DetectorsDetectToxicityBursts :many
WITH active AS (
  SELECT id
  FROM commenters
  WHERE last_seen > NOW() - INTERVAL '30 days'
  ORDER BY last_seen DESC NULLS LAST
  LIMIT sqlc.arg(active_limit)::int
)
SELECT a.id,
       (pick.blob->>'mean')::float8 AS mean_tox,
       COALESCE(ARRAY(SELECT jsonb_array_elements_text(pick.blob->'ids')), ARRAY[]::text[])::text[] AS comment_ids
FROM active a
JOIN (SELECT sqlc.arg(min_toxicity)::float8 AS min_tox) args ON true
JOIN LATERAL (
  SELECT (
    SELECT jsonb_build_object(
      'mean', avg(recent.toxicity),
      'n', count(*),
      'ids', COALESCE(to_jsonb(array_agg(recent.comment_id::text ORDER BY recent.ts DESC)), '[]'::jsonb)
    )
    FROM (
      SELECT cs.toxicity, cs.comment_id, COALESCE(vc.published_at, cs.scored_at) AS ts
      FROM video_comments vc
      JOIN comment_scores cs ON cs.comment_id = vc.id
      WHERE vc.commenter_id = a.id AND cs.toxicity IS NOT NULL
      ORDER BY COALESCE(vc.published_at, cs.scored_at) DESC
      LIMIT sqlc.arg(lookback)::int
    ) recent
  ) AS blob
) pick ON true
WHERE (pick.blob->>'n')::int >= 3
  AND (pick.blob->>'mean')::float8 >= args.min_tox
ORDER BY (pick.blob->>'mean')::float8 DESC
LIMIT sqlc.arg(batch_limit)::int;

-- source: inline:detectSockSuggestions
-- name: DetectorsDetectSockSuggestions :many
SELECT id, style_features, style_n
FROM commenters
WHERE style_n >= $1 AND style_features <> '{}'::jsonb
ORDER BY last_seen DESC NULLS LAST
LIMIT $2;

-- source: inline:maintainCommentedByEdges
-- name: DetectorsMaintainCommentedByEdges :many
WITH sparse AS (
  SELECT id FROM commenters WHERE channel_id IS NOT NULL
  UNION
  SELECT commenter_id FROM osint_flags
  WHERE dismissed_at IS NULL AND commenter_id IS NOT NULL
  UNION
  SELECT a_id FROM commenter_links WHERE kind = 'user'
  UNION
  SELECT b_id FROM commenter_links WHERE kind = 'user'
)
SELECT DISTINCT v.channel_row_id, s.id, vc.video_id
FROM sparse s
JOIN video_comments vc ON vc.commenter_id = s.id
JOIN videos v ON v.id = vc.video_id
WHERE v.channel_row_id IS NOT NULL
ORDER BY v.channel_row_id, s.id
LIMIT $1;

-- source: inline:tablesReady
-- name: DetectorsTablesReady :one
SELECT EXISTS (
  SELECT 1 FROM information_schema.tables
  WHERE table_schema = 'public' AND table_name = 'osint_flags'
);
