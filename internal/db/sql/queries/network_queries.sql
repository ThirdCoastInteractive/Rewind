-- name: ListNetworkChannels :many
SELECT ch.*, COALESCE(cr.name, '')::text AS creator_name,
 (SELECT count(*) FROM videos v WHERE v.channel_row_id=ch.id)::bigint AS video_count
FROM channels ch LEFT JOIN creators cr ON cr.id=ch.creator_id
ORDER BY ch.uploader, ch.id;

-- name: GetNetworkXChannel :one
SELECT * FROM channels
WHERE platform IN ('twitter','x') AND (
 lower(ltrim(identity_key,'@'))=sqlc.arg(handle)
 OR lower(substring(canonical_url from '^https?://(?:www\.)?(?:x|twitter)\.com/([^/?#]+)'))=sqlc.arg(handle)
)
ORDER BY created_at,id LIMIT 1;

-- name: ListNetworkContext :many
WITH own_windows AS MATERIALIZED (
 SELECT cw.id
 FROM videos v JOIN context_windows cw ON cw.video_id = v.id
 WHERE v.channel_row_id = ANY(sqlc.arg(channel_ids)::uuid[]) AND NOT cw.stale AND cw.kind = 'window'
), own_topics AS (
 SELECT DISTINCT x.topic_slug
 FROM own_windows w JOIN context_window_topics x ON x.window_id = w.id
), shared AS MATERIALIZED (
 SELECT x.window_id, array_agg(t.title ORDER BY x.topic_slug, t.title)::text[] AS titles
 FROM own_topics o
 JOIN context_window_topics x ON x.topic_slug = o.topic_slug
 JOIN topics t ON t.slug = x.topic_slug
 GROUP BY x.window_id
), candidate_ids AS (
 SELECT id FROM own_windows
 UNION
 SELECT window_id FROM shared
), candidates AS (
 SELECT cw.id, cw.video_id, cw.updated_at,
        (v.channel_row_id = ANY(sqlc.arg(channel_ids)::uuid[]))::boolean AS selected_channel,
        COALESCE(s.titles, ARRAY[]::text[]) AS shared_topics
 FROM candidate_ids c JOIN context_windows cw ON cw.id = c.id
 JOIN videos v ON v.id = cw.video_id
 LEFT JOIN shared s ON s.window_id = c.id
 WHERE NOT cw.stale AND cw.kind = 'window'
 AND (sqlc.arg(query)::text = '' OR concat_ws(' ', cw.title, cw.summary, array_to_string(cw.topics, ' '), array_to_string(cw.entities, ' ')) ILIKE '%' || sqlc.arg(query) || '%')
), ranked AS (
 SELECT *, row_number() OVER (PARTITION BY selected_channel ORDER BY cardinality(shared_topics) DESC, updated_at DESC, id) AS position
 FROM candidates
), page AS MATERIALIZED (
 -- At most 15 rows per true, false or NULL group. Bound hydration estimates too.
 SELECT * FROM ranked WHERE position <= 15 LIMIT 45
)
SELECT cw.id, cw.video_id, cw.start_ts, cw.end_ts, cw.title, cw.summary, cw.topics, cw.entities,
       v.title AS video_title, v.uploader, p.selected_channel, p.shared_topics
FROM page p JOIN context_windows cw ON cw.id = p.id JOIN videos v ON v.id = p.video_id
ORDER BY p.selected_channel DESC, p.position;

-- Sparse commenter nodes for /network (watchlisted, open flag, user link, or channel_id).
-- Rank the exact count cutoff from a narrow index, then read names only for cutoff ties.
-- name: ListCommenterNetworkNodes :many
WITH external_ids AS MATERIALIZED (
  SELECT w.commenter_id FROM commenter_watchlist w
  UNION
  SELECT f.commenter_id FROM osint_flags f
  WHERE f.dismissed_at IS NULL AND f.commenter_id IS NOT NULL
  UNION
  SELECT l.a_id FROM commenter_links l WHERE l.kind = 'user'
  UNION
  SELECT l.b_id FROM commenter_links l WHERE l.kind = 'user'
), channel_top_counts AS MATERIALIZED (
  SELECT c.id, c.comment_count
  FROM commenters c
  WHERE c.channel_id IS NOT NULL
  ORDER BY c.comment_count DESC
  LIMIT 200
), external_id_count AS MATERIALIZED (
  SELECT count(*) AS n FROM external_ids
), rank_prefix AS MATERIALIZED (
  -- 10,000 rows bound the ordered scan; one sentinel detects a cutoff tie.
  SELECT c.id, c.comment_count
  FROM commenters c
  WHERE (SELECT n FROM external_id_count) >= 200
  ORDER BY c.comment_count DESC
  LIMIT 10001
), prefix_hits AS MATERIALIZED (
  SELECT r.id, r.comment_count
  FROM rank_prefix r
  JOIN external_ids s ON s.commenter_id = r.id
), prefix_hit_count AS MATERIALIZED (
  SELECT count(*) AS n FROM prefix_hits
), prefix_top_counts AS MATERIALIZED (
  SELECT comment_count
  FROM prefix_hits
  ORDER BY comment_count DESC
  LIMIT 200
), prefix_cutoff AS MATERIALIZED (
  SELECT min(comment_count) AS comment_count FROM prefix_top_counts
), prefix_tail AS MATERIALIZED (
  SELECT count(*) AS n, min(comment_count) AS comment_count FROM rank_prefix
), prefix_is_complete AS MATERIALIZED (
  -- Strict inequality proves the prefix contains every row at the cutoff.
  SELECT (SELECT n FROM prefix_tail) < 10001
      OR (SELECT comment_count FROM prefix_tail) < (SELECT comment_count FROM prefix_cutoff) AS complete
), external_counts AS MATERIALIZED (
  -- Fall back to ID lookups when there are too few hits or ties cross the sentinel.
  SELECT c.id, c.comment_count
  FROM external_ids s
  JOIN commenters c ON c.id = s.commenter_id
  WHERE (SELECT n FROM prefix_hit_count) < 200
     OR NOT (SELECT complete FROM prefix_is_complete)
), external_top_counts AS MATERIALIZED (
  SELECT * FROM (
    SELECT id, comment_count
    FROM prefix_hits
    WHERE (SELECT n FROM prefix_hit_count) >= 200
    ORDER BY comment_count DESC
    LIMIT 200
  ) ranked_prefix_hits
  UNION ALL
  SELECT * FROM (
    SELECT id, comment_count
    FROM external_counts
    ORDER BY comment_count DESC
    LIMIT 200
  ) ranked_external_ids
), candidate_top_counts AS MATERIALIZED (
  SELECT id, comment_count FROM channel_top_counts
  UNION
  SELECT id, comment_count FROM external_top_counts
), top_counts AS MATERIALIZED (
  SELECT comment_count
  FROM candidate_top_counts
  ORDER BY comment_count DESC
  LIMIT 200
), cutoff AS MATERIALIZED (
  SELECT min(comment_count) AS comment_count FROM top_counts
), rank_prefix_fast_path AS MATERIALIZED (
  SELECT (SELECT n FROM prefix_hit_count) >= 200
     AND (SELECT complete FROM prefix_is_complete) AS ready
), ranked AS MATERIALIZED (
  SELECT * FROM (
    SELECT c.id, c.comment_count, c.display_name
    FROM commenters c
    WHERE c.channel_id IS NOT NULL
      AND c.comment_count >= (SELECT comment_count FROM cutoff)
    ORDER BY c.comment_count DESC, c.display_name, c.id
    LIMIT 200
  ) channel_ranked
  UNION
  SELECT * FROM (
    SELECT c.id, r.comment_count, c.display_name
    FROM prefix_hits r
    JOIN commenters c ON c.id = r.id
    WHERE r.comment_count >= (SELECT comment_count FROM cutoff)
      AND (SELECT ready FROM rank_prefix_fast_path)
    ORDER BY r.comment_count DESC, c.display_name, c.id
    LIMIT 200
  ) fast_ranked_external
  UNION
  SELECT * FROM (
    SELECT c.id, x.comment_count, c.display_name
    FROM external_counts x
    JOIN commenters c ON c.id = x.id
    WHERE x.comment_count >= (SELECT comment_count FROM cutoff)
      AND NOT (SELECT ready FROM rank_prefix_fast_path)
    ORDER BY x.comment_count DESC, c.display_name, c.id
    LIMIT 200
  ) fallback_ranked_external
)
SELECT c.id,
       c.source,
       c.display_name,
       c.author_url,
       c.comment_count,
       c.channel_id,
       EXISTS (
         SELECT 1 FROM commenter_watchlist w
         WHERE w.commenter_id = c.id AND w.user_id = sqlc.arg(user_id)
       ) AS watchlisted,
       COALESCE((
         SELECT array_agg(DISTINCT f.kind ORDER BY f.kind)
         FROM osint_flags f
         WHERE f.commenter_id = c.id AND f.dismissed_at IS NULL
       ), '{}'::text[])::text[] AS open_flag_kinds
FROM ranked r
JOIN commenters c ON c.id = r.id
ORDER BY r.comment_count DESC, r.display_name, r.id
LIMIT 200;
-- Pre-aggregated commenter edges (strongest-N).
-- name: ListCommenterNetworkEdges :many
WITH sparse AS MATERIALIZED (
  SELECT c.id FROM commenters c WHERE c.channel_id IS NOT NULL
  UNION
  SELECT w.commenter_id FROM commenter_watchlist w
  UNION
  SELECT f.commenter_id FROM osint_flags f
  WHERE f.dismissed_at IS NULL AND f.commenter_id IS NOT NULL
  UNION
  SELECT l.a_id FROM commenter_links l WHERE l.kind = 'user'
  UNION
  SELECT l.b_id FROM commenter_links l WHERE l.kind = 'user'
), edge_rows AS (
  SELECT e.id::text AS id,
         e.from_channel_id,
         e.commenter_id,
         NULL::uuid AS peer_commenter_id,
         e.kind,
         e.weight::float8 AS weight,
         COALESCE(e.evidence->>'summary', e.kind)::text AS evidence,
         e.video_id
  FROM (
    SELECT e.*
    FROM commenter_edges e
    WHERE e.commenter_id IN (SELECT id FROM sparse)
      AND (e.kind <> 'commented_by' OR e.from_channel_id IS NOT NULL)
    ORDER BY e.weight DESC, e.id
    LIMIT 200
  ) e
  UNION ALL
  SELECT ('style:' || l.a_id::text || ':' || l.b_id::text) AS id,
         NULL::uuid AS from_channel_id,
         l.a_id AS commenter_id,
         l.b_id AS peer_commenter_id,
         'style'::text AS kind,
         GREATEST(l.score, 1)::float8 AS weight,
         COALESCE(l.evidence->>'summary', 'style suggestion')::text AS evidence,
         NULL::uuid AS video_id
  FROM (
    SELECT l.*
    FROM commenter_links l
    WHERE l.kind = 'style'
      AND l.a_id IN (SELECT id FROM sparse)
      AND l.b_id IN (SELECT id FROM sparse)
    ORDER BY GREATEST(l.score, 1) DESC, l.a_id, l.b_id
    LIMIT 200
  ) l
)
SELECT id, from_channel_id, commenter_id, peer_commenter_id, kind, weight, evidence, video_id
FROM edge_rows
ORDER BY weight DESC, id
LIMIT 200;
