package content

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/utils/commentfmt"
)

// These pool queries mirror ListCommenterNetworkNodes / ListCommenterNetworkEdges
// in network_queries.sql and scan directly into the page's view models.
const listCommenterNetworkNodesSQL = `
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
         WHERE w.commenter_id = c.id AND w.user_id = $1
       ) AS watchlisted,
       COALESCE((
         SELECT array_agg(DISTINCT f.kind ORDER BY f.kind)
         FROM osint_flags f
         WHERE f.commenter_id = c.id AND f.dismissed_at IS NULL
       ), '{}'::text[])::text[] AS open_flag_kinds
FROM ranked r
JOIN commenters c ON c.id = r.id
ORDER BY r.comment_count DESC, r.display_name, r.id
LIMIT 200;`

const listCommenterNetworkEdgesSQL = `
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
LIMIT 200`

const getCommenterNetworkInspectorSQL = `
SELECT c.id,
       c.source,
       c.display_name,
       c.author_url,
       c.comment_count,
       c.channel_id,
       EXISTS (
         SELECT 1 FROM commenter_watchlist w
         WHERE w.commenter_id = c.id AND w.user_id = $2
       ) AS watchlisted,
       COALESCE((
         SELECT array_agg(DISTINCT f.kind ORDER BY f.kind)
         FROM osint_flags f
         WHERE f.commenter_id = c.id AND f.dismissed_at IS NULL
       ), '{}'::text[])::text[] AS open_flag_kinds,
       (
         SELECT avg(cs.sentiment)
         FROM video_comments vc
         JOIN comment_scores cs ON cs.comment_id = vc.id
         WHERE vc.commenter_id = c.id AND cs.sentiment IS NOT NULL
       ) AS mean_sentiment,
       (
         SELECT avg(cs.toxicity)
         FROM video_comments vc
         JOIN comment_scores cs ON cs.comment_id = vc.id
         WHERE vc.commenter_id = c.id AND cs.toxicity IS NOT NULL
       ) AS mean_toxicity
FROM commenters c
WHERE c.id = $1`

func loadNetworkCommenters(ctx context.Context, dbc *db.DatabaseConnection, userID pgtype.UUID) ([]templates.NetworkCommenter, []templates.NetworkCommenterEdge, error) {
	if dbc == nil || dbc.Pool == nil {
		return nil, nil, errors.New("commenter network: database unavailable")
	}
	nodes, err := queryCommenterNetworkNodes(ctx, dbc, userID)
	if err != nil {
		return nil, nil, fmt.Errorf("commenter network nodes: %w", err)
	}
	edges, err := queryCommenterNetworkEdges(ctx, dbc)
	if err != nil {
		return nil, nil, fmt.Errorf("commenter network edges: %w", err)
	}
	return nodes, edges, nil
}

func queryCommenterNetworkNodes(ctx context.Context, dbc *db.DatabaseConnection, userID pgtype.UUID) ([]templates.NetworkCommenter, error) {
	rows, err := sqlcQueries(dbc).ListCommenterNetworkNodes2Args(ctx, userID)
	if err != nil {
		return nil, err
	}
	var out []templates.NetworkCommenter
	for _, sqlcRow := range rows {
		var (
			id, channelID pgtype.UUID
			n             templates.NetworkCommenter
		)
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&id, sqlcRow.ID); err != nil {
				return err
			}
			if err := sqlcAssign(&n.Source, sqlcRow.Source); err != nil {
				return err
			}
			if err := sqlcAssign(&n.DisplayName, sqlcRow.DisplayName); err != nil {
				return err
			}
			if err := sqlcAssign(&n.AuthorURL, sqlcRow.AuthorURL); err != nil {
				return err
			}
			if err := sqlcAssign(&n.CommentCount, sqlcRow.CommentCount); err != nil {
				return err
			}
			if err := sqlcAssign(&channelID, sqlcRow.ChannelID); err != nil {
				return err
			}
			if err := sqlcAssign(&n.Watchlisted, sqlcRow.Watchlisted); err != nil {
				return err
			}
			if err := sqlcAssign(&n.OpenFlagKinds, sqlcRow.OpenFlagKinds); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, err
		}
		n.ID = id.String()
		n.DisplayName = strings.TrimSpace(commentfmt.NormalizeEmotes(n.DisplayName))
		if channelID.Valid {
			n.ChannelID = channelID.String()
		}
		if n.OpenFlagKinds == nil {
			n.OpenFlagKinds = []string{}
		}
		out = append(out, n)
	}
	return out, err
}

func queryCommenterNetworkEdges(ctx context.Context, dbc *db.DatabaseConnection) ([]templates.NetworkCommenterEdge, error) {
	return scanCommenterNetworkEdges(ctx, dbc, listCommenterNetworkEdgesSQL)
}

func scanCommenterNetworkEdges(ctx context.Context, dbc *db.DatabaseConnection, sql string) ([]templates.NetworkCommenterEdge, error) {
	rows, err := dbc.Query(ctx, sql)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []templates.NetworkCommenterEdge
	for rows.Next() {
		var (
			fromChannel, commenter, peer, video pgtype.UUID
			e                                   templates.NetworkCommenterEdge
			weight                              float64
		)
		if err := rows.Scan(&e.ID, &fromChannel, &commenter, &peer, &e.Kind, &weight, &e.Evidence, &video); err != nil {
			return nil, err
		}
		if fromChannel.Valid {
			e.FromChannelID = fromChannel.String()
		}
		if commenter.Valid {
			e.CommenterID = commenter.String()
		}
		if peer.Valid {
			e.PeerCommenterID = peer.String()
		}
		if video.Valid {
			e.VideoID = video.String()
		}
		e.Weight = weight
		out = append(out, e)
	}
	return out, rows.Err()
}

func loadNetworkCommenterInspector(ctx context.Context, dbc *db.DatabaseConnection, commenterID, userID pgtype.UUID) (*templates.NetworkCommenter, error) {
	row := dbc.QueryRow(ctx, getCommenterNetworkInspectorSQL, commenterID, userID)
	var (
		id, channelID pgtype.UUID
		n             templates.NetworkCommenter
		meanSentiment pgtype.Float8
		meanToxicity  pgtype.Float8
	)
	if err := row.Scan(
		&id, &n.Source, &n.DisplayName, &n.AuthorURL, &n.CommentCount, &channelID,
		&n.Watchlisted, &n.OpenFlagKinds, &meanSentiment, &meanToxicity,
	); err != nil {
		return nil, err
	}
	n.ID = id.String()
	n.DisplayName = strings.TrimSpace(commentfmt.NormalizeEmotes(n.DisplayName))
	if channelID.Valid {
		n.ChannelID = channelID.String()
	}
	if n.OpenFlagKinds == nil {
		n.OpenFlagKinds = []string{}
	}
	if meanSentiment.Valid {
		v := meanSentiment.Float64
		n.MeanSentiment = &v
	}
	if meanToxicity.Valid {
		v := meanToxicity.Float64
		n.MeanToxicity = &v
	}
	return &n, nil
}
