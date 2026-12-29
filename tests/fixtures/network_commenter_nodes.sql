-- Read-only regression fixture for the Network commenter top-200 query.
-- Run with psql against a disposable connection; all tables/views are TEMP and rolled back.
BEGIN;
SET LOCAL statement_timeout = '8s';

CREATE TEMP TABLE commenters (
  id uuid PRIMARY KEY,
  source text,
  display_name text,
  author_url text,
  comment_count bigint NOT NULL,
  channel_id uuid
);
CREATE TEMP TABLE commenter_watchlist (user_id uuid, commenter_id uuid);
CREATE TEMP TABLE osint_flags (commenter_id uuid, kind text, dismissed_at timestamptz);
CREATE TEMP TABLE commenter_links (a_id uuid, b_id uuid, kind text, score double precision DEFAULT 0, evidence jsonb DEFAULT '{}'::jsonb);
CREATE TEMP TABLE commenter_edges (
  id uuid PRIMARY KEY, from_channel_id uuid, commenter_id uuid, kind text,
  weight double precision NOT NULL, evidence jsonb DEFAULT '{}'::jsonb, video_id uuid
);

-- 250 tied flag candidates straddle the 200-row cutoff. Higher-count channel,
-- watchlist, and user-link candidates exercise every sparse source and overlaps.
INSERT INTO commenters
SELECT md5(i::text)::uuid, 'youtube', 'name' || lpad(i::text,4,'0'), 'url' || i,
       CASE WHEN i <= 250 THEN 5 WHEN i <= 260 THEN 100
            WHEN i <= 270 THEN 20 WHEN i <= 280 THEN 10
            WHEN i <= 3000 THEN 50 ELSE 0 END,
       CASE WHEN i BETWEEN 251 AND 260 THEN md5('channel' || i)::uuid END
FROM generate_series(1,3000) AS i;
UPDATE commenters SET display_name = repeat('x', 4096) WHERE id = md5('261')::uuid;
INSERT INTO osint_flags
SELECT md5(i::text)::uuid, 'raid', NULL FROM generate_series(1,250) AS i;
-- A dismissed flag and an open flag outside the sparse set must not qualify.
INSERT INTO osint_flags VALUES
  (md5('1001')::uuid, 'toxicity_burst', NULL),
  (md5('1002')::uuid, 'raid', now());
INSERT INTO commenter_watchlist
SELECT md5(i::text)::uuid, md5(i::text)::uuid FROM generate_series(261,270) AS i;
-- IDs 1-5 already qualify through flags; link endpoints add new candidates too.
INSERT INTO commenter_links (a_id, b_id, kind)
SELECT md5(i::text)::uuid, md5((1000+i)::text)::uuid, 'user'
FROM generate_series(1,5) AS i;
-- Lots of sparse style links exercise the independent bounded style top-N.
INSERT INTO commenter_links (a_id, b_id, kind, score, evidence)
SELECT md5(i::text)::uuid, md5(j::text)::uuid, 'style',
       CASE WHEN (i+j) % 2 = 0 THEN 0.5 ELSE 2.0 END,
       jsonb_build_object('summary', 'style ' || i || ':' || j)
FROM generate_series(1,250) AS i
CROSS JOIN generate_series(251,270) AS j;
UPDATE commenter_links SET score = 270.00000000000006
WHERE kind = 'style' AND a_id = md5('1')::uuid AND b_id = md5('251')::uuid;
UPDATE commenter_links SET score = 270.00000000000003
WHERE kind = 'style' AND a_id = md5('2')::uuid AND b_id = md5('252')::uuid;
-- Dense ineligible edges have high weights; sparse edge results still use the
-- exact weight/id ranking after eligibility is applied.
INSERT INTO commenter_edges (id, from_channel_id, commenter_id, kind, weight, evidence, video_id)
SELECT md5('edge-' || i)::uuid,
       CASE WHEN i % 3 = 0 THEN md5('channel-' || i)::uuid END,
       md5(i::text)::uuid,
       CASE WHEN i % 3 = 0 THEN 'campaign' ELSE 'commented_by' END,
       CASE WHEN i > 270 THEN 10000 - i ELSE i END,
       jsonb_build_object('summary', 'edge ' || i),
       NULL
FROM generate_series(1,700) AS i;

CREATE TEMP VIEW network_nodes_old AS
WITH sparse AS (
  SELECT c.id FROM commenters c WHERE c.channel_id IS NOT NULL
  UNION SELECT w.commenter_id FROM commenter_watchlist w
  UNION SELECT f.commenter_id FROM osint_flags f
    WHERE f.dismissed_at IS NULL AND f.commenter_id IS NOT NULL
  UNION SELECT l.a_id FROM commenter_links l WHERE l.kind = 'user'
  UNION SELECT l.b_id FROM commenter_links l WHERE l.kind = 'user'
)
SELECT c.id, c.source, c.display_name, c.author_url, c.comment_count, c.channel_id,
       EXISTS (SELECT 1 FROM commenter_watchlist w WHERE w.commenter_id = c.id
               AND w.user_id = '00000000-0000-0000-0000-000000000000') AS watchlisted,
       COALESCE((SELECT array_agg(DISTINCT f.kind ORDER BY f.kind) FROM osint_flags f
                 WHERE f.commenter_id = c.id AND f.dismissed_at IS NULL), '{}'::text[])::text[] AS open_flag_kinds
FROM commenters c
WHERE c.id IN (SELECT id FROM sparse)
ORDER BY c.comment_count DESC, c.display_name, c.id
LIMIT 200;

CREATE TEMP VIEW network_nodes_new AS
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
  SELECT (SELECT n FROM prefix_tail) < 10001
      OR (SELECT comment_count FROM prefix_tail) < (SELECT comment_count FROM prefix_cutoff) AS complete
), external_counts AS MATERIALIZED (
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
         WHERE w.commenter_id = c.id AND w.user_id = '00000000-0000-0000-0000-000000000000'
       ) AS watchlisted,
       COALESCE((
         SELECT array_agg(DISTINCT f.kind ORDER BY f.kind)
         FROM osint_flags f
         WHERE f.commenter_id = c.id AND f.dismissed_at IS NULL
       ), '{}'::text[])::text[] AS open_flag_kinds
FROM ranked r
JOIN commenters c ON c.id = r.id
ORDER BY r.comment_count DESC, r.display_name, r.id
LIMIT 200;;

CREATE FUNCTION pg_temp.assert_network_nodes_equivalent(expected_rows integer) RETURNS void
LANGUAGE plpgsql AS $$
DECLARE old_rows integer; new_rows integer;
BEGIN
  SELECT count(*) INTO old_rows FROM network_nodes_old;
  SELECT count(*) INTO new_rows FROM network_nodes_new;
  IF old_rows <> expected_rows OR new_rows <> expected_rows
     OR EXISTS (SELECT * FROM network_nodes_old EXCEPT ALL SELECT * FROM network_nodes_new)
     OR EXISTS (SELECT * FROM network_nodes_new EXCEPT ALL SELECT * FROM network_nodes_old) THEN
    RAISE EXCEPTION 'Network node results differ: old %, new %, expected %', old_rows, new_rows, expected_rows;
  END IF;
END;
$$;

SELECT 'tie boundary, duplicate sources, long name, open/dismissed flags' AS fixture_case,
       count(*) AS rows, min(display_name) FILTER (WHERE comment_count = 5) AS first_tied_name,
       max(display_name) FILTER (WHERE comment_count = 5) AS last_tied_name
FROM network_nodes_new;
SELECT pg_temp.assert_network_nodes_equivalent(200);

-- Force a 10,001-row prefix whose tail ties the eligible cutoff. The full
-- external-ID fallback must recover all candidates when the prefix is incomplete.
INSERT INTO commenters
SELECT md5(i::text)::uuid, 'youtube', 'boundary' || lpad(i::text,5,'0'), 'url' || i, 5, NULL
FROM generate_series(3001,11000) AS i;
SELECT 'cutoff tie crosses rank prefix sentinel' AS fixture_case, count(*) AS rows
FROM network_nodes_new;
SELECT pg_temp.assert_network_nodes_equivalent(200);

CREATE TEMP VIEW network_edges_old AS
WITH sparse AS (
  SELECT c.id FROM commenters c WHERE c.channel_id IS NOT NULL
  UNION SELECT w.commenter_id FROM commenter_watchlist w
  UNION SELECT f.commenter_id FROM osint_flags f WHERE f.dismissed_at IS NULL AND f.commenter_id IS NOT NULL
  UNION SELECT l.a_id FROM commenter_links l WHERE l.kind = 'user'
  UNION SELECT l.b_id FROM commenter_links l WHERE l.kind = 'user'
), edge_rows AS (
  SELECT e.id::text AS id, e.from_channel_id, e.commenter_id, NULL::uuid AS peer_commenter_id,
         e.kind, e.weight::float8 AS weight,
         COALESCE(e.evidence->>'summary', e.kind)::text AS evidence, e.video_id
  FROM commenter_edges e
  WHERE e.commenter_id IN (SELECT id FROM sparse)
    AND (e.kind <> 'commented_by' OR e.from_channel_id IS NOT NULL)
  UNION ALL
  SELECT ('style:' || l.a_id::text || ':' || l.b_id::text), NULL::uuid, l.a_id, l.b_id,
         'style'::text, GREATEST(l.score, 1)::float8,
         COALESCE(l.evidence->>'summary', 'style suggestion')::text, NULL::uuid
  FROM commenter_links l
  WHERE l.kind = 'style' AND l.a_id IN (SELECT id FROM sparse) AND l.b_id IN (SELECT id FROM sparse)
)
SELECT * FROM edge_rows ORDER BY weight DESC, id LIMIT 200;

CREATE TEMP VIEW network_edges_new AS
WITH sparse AS MATERIALIZED (
  SELECT c.id FROM commenters c WHERE c.channel_id IS NOT NULL
  UNION SELECT w.commenter_id FROM commenter_watchlist w
  UNION SELECT f.commenter_id FROM osint_flags f WHERE f.dismissed_at IS NULL AND f.commenter_id IS NOT NULL
  UNION SELECT l.a_id FROM commenter_links l WHERE l.kind = 'user'
  UNION SELECT l.b_id FROM commenter_links l WHERE l.kind = 'user'
), edge_rows AS (
  SELECT e.id::text AS id, e.from_channel_id, e.commenter_id, NULL::uuid AS peer_commenter_id,
         e.kind, e.weight::float8 AS weight,
         COALESCE(e.evidence->>'summary', e.kind)::text AS evidence, e.video_id
  FROM (
    SELECT e.* FROM commenter_edges e
    WHERE e.commenter_id IN (SELECT id FROM sparse)
      AND (e.kind <> 'commented_by' OR e.from_channel_id IS NOT NULL)
    ORDER BY e.weight DESC, e.id LIMIT 200
  ) e
  UNION ALL
  SELECT ('style:' || l.a_id::text || ':' || l.b_id::text), NULL::uuid, l.a_id, l.b_id,
         'style'::text, GREATEST(l.score, 1)::float8,
         COALESCE(l.evidence->>'summary', 'style suggestion')::text, NULL::uuid
  FROM (
    SELECT l.* FROM commenter_links l
    WHERE l.kind = 'style' AND l.a_id IN (SELECT id FROM sparse) AND l.b_id IN (SELECT id FROM sparse)
    ORDER BY GREATEST(l.score, 1) DESC, l.a_id, l.b_id LIMIT 200
  ) l
)
SELECT * FROM edge_rows ORDER BY weight DESC, id LIMIT 200;

CREATE FUNCTION pg_temp.assert_network_edges_equivalent() RETURNS void
LANGUAGE plpgsql AS $$
DECLARE old_rows integer; new_rows integer;
BEGIN
  SELECT count(*) INTO old_rows FROM network_edges_old;
  SELECT count(*) INTO new_rows FROM network_edges_new;
  IF old_rows <> 200 OR new_rows <> 200
     OR EXISTS (SELECT * FROM network_edges_old EXCEPT ALL SELECT * FROM network_edges_new)
     OR EXISTS (SELECT * FROM network_edges_new EXCEPT ALL SELECT * FROM network_edges_old) THEN
    RAISE EXCEPTION 'Network edge results differ: old %, new %', old_rows, new_rows;
  END IF;
END;
$$;
SELECT 'bounded edge and style top-N equivalence' AS fixture_case,
       count(*) AS rows, min(weight) AS min_weight, max(weight) AS max_weight
FROM network_edges_new;
SELECT pg_temp.assert_network_edges_equivalent();

-- Guarantee the incomplete-prefix branch: every row is eligible at the same
-- count, so the 10,001-row prefix cannot include all tied display names.
UPDATE commenters SET comment_count = 5;
INSERT INTO osint_flags (commenter_id, kind, dismissed_at)
SELECT id, 'raid', NULL FROM commenters;
SELECT 'all sparse candidates tie across rank prefix' AS fixture_case, count(*) AS rows
FROM network_nodes_new;
SELECT pg_temp.assert_network_nodes_equivalent(200);

-- Fewer than 200 candidates must all survive, with no artificial cutoff.
TRUNCATE commenter_watchlist, osint_flags, commenter_links;
UPDATE commenters SET channel_id = NULL;
UPDATE commenters SET channel_id = md5('small-channel')::uuid
WHERE id IN (SELECT md5(i::text)::uuid FROM generate_series(1,20) AS i);
SELECT 'fewer than 200 candidates' AS fixture_case, count(*) AS rows FROM network_nodes_new;
SELECT pg_temp.assert_network_nodes_equivalent(20);

-- Empty sparse input must produce no rows (the NULL cutoff filters everything).
UPDATE commenters SET channel_id = NULL;
SELECT 'empty candidates' AS fixture_case, count(*) AS rows FROM network_nodes_new;
SELECT pg_temp.assert_network_nodes_equivalent(0);
ROLLBACK;
