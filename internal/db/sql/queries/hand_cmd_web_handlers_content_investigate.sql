-- Queries moved out of cmd/web/handlers/content/investigate.go.
-- The SQL text matches the previous Go statement.

-- source: inline:HandleInvestigateWatch
-- name: InvestigateHandleInvestigateWatch :exec
INSERT INTO commenter_watchlist (user_id, commenter_id, note)
			VALUES ($1, $2, $3)
			ON CONFLICT (user_id, commenter_id)
			DO UPDATE SET note = EXCLUDED.note;

-- source: inline:HandleInvestigateUnwatch
-- name: InvestigateHandleInvestigateUnwatch :exec
DELETE FROM commenter_watchlist
			WHERE user_id = $1 AND commenter_id = $2;

-- source: inline:HandleInvestigateDismissFlag
-- name: InvestigateHandleInvestigateDismissFlag :exec
UPDATE osint_flags
			SET dismissed_at = NOW(), dismissed_by = $2
			WHERE id = $1 AND dismissed_at IS NULL;

-- source: inline:HandleInvestigateLinkCommenters
-- name: InvestigateHandleInvestigateLinkCommenters :exec
INSERT INTO commenter_links (a_id, b_id, kind, score, evidence, created_by)
			VALUES (
				LEAST($1::uuid, $2::uuid),
				GREATEST($1::uuid, $2::uuid),
				'user',
				1,
				'{}'::jsonb,
				$3
			)
			ON CONFLICT (a_id, b_id, kind)
			DO UPDATE SET
				score = EXCLUDED.score,
				created_by = COALESCE(EXCLUDED.created_by, commenter_links.created_by);

-- source: inline:loadWatchlist
-- name: InvestigateLoadWatchlist :many
SELECT w.commenter_id, w.note, w.created_at,
		       c.display_name, c.author_id, c.source, c.comment_count, c.last_seen,
		       (SELECT count(DISTINCT vc.video_id) FROM video_comments vc WHERE vc.commenter_id = c.id)
		FROM commenter_watchlist w
		JOIN commenters c ON c.id = w.commenter_id
		WHERE w.user_id = $1
		ORDER BY w.created_at DESC;

-- source: inline:loadCommenterCards
-- name: InvestigateLoadCommenterCards :many
SELECT id, display_name, author_id, comment_count, first_seen
		FROM commenters
		WHERE id = ANY($1)
		ORDER BY comment_count DESC, display_name
		LIMIT 8;

-- source: inline:fillCommenterCardCounts
-- name: InvestigateFillCommenterCardCounts :many
SELECT commenter_id::text, count(DISTINCT video_id)
		FROM video_comments
		WHERE commenter_id = ANY($1)
		GROUP BY 1;

-- source: inline:fillCommenterCardCounts
-- name: InvestigateFillCommenterCardCounts2 :many
SELECT commenter_id::text,
		       (date_trunc('day', now())::date - date_trunc('day', COALESCE(published_at, created_at))::date)::int,
		       count(*)
		FROM video_comments
		WHERE commenter_id = ANY($1)
		  AND COALESCE(published_at, created_at) >= date_trunc('day', now()) - interval '29 days'
		GROUP BY 1, 2;

-- source: inline:loadCommenterActivity
-- name: InvestigateLoadCommenterActivity :many
SELECT (date_trunc('day', now())::date - date_trunc('day', COALESCE(published_at, created_at))::date)::int AS ago,
		       count(*)
		FROM video_comments
		WHERE commenter_id = $1
		  AND COALESCE(published_at, created_at) >= date_trunc('day', now()) - interval '29 days'
		GROUP BY 1;

-- source: inline:loadOpenFlags
-- name: InvestigateLoadOpenFlags :many
SELECT f.id, f.kind, f.commenter_id, f.video_id, f.campaign_id, f.score, f.evidence, f.created_at,
		       COALESCE(c.display_name, '')
		FROM osint_flags f
		LEFT JOIN commenters c ON c.id = f.commenter_id
		WHERE f.dismissed_at IS NULL
		ORDER BY f.created_at DESC
		LIMIT 200;

-- source: inline:loadRecentCampaigns
-- name: InvestigateLoadRecentCampaigns :many
SELECT id, kind, normalized_text, first_seen, last_seen,
		       comment_count, commenter_count, video_count, evidence
		FROM campaigns
		ORDER BY last_seen DESC, created_at DESC
		LIMIT $1;

-- source: inline:loadCommenterDossier
-- name: InvestigateLoadCommenterDossier :one
SELECT id, source, author_id, author_url, display_name, first_seen, last_seen, comment_count
		FROM commenters WHERE id = $1;

-- source: inline:loadCommenterDossier
-- name: InvestigateLoadCommenterDossier2 :one
SELECT EXISTS(
			SELECT 1 FROM commenter_watchlist WHERE user_id = $1 AND commenter_id = $2
		);

-- source: inline:loadCommenterDossier
-- name: InvestigateLoadCommenterDossier3 :one
SELECT AVG(s.sentiment)::float8, AVG(s.toxicity)::float8
		FROM video_comments c
		JOIN comment_scores s ON s.comment_id = c.id
		WHERE c.commenter_id = $1;

-- source: inline:loadCommenterDossier
-- name: InvestigateLoadCommenterDossier4 :one
SELECT count(DISTINCT video_id) FROM video_comments WHERE commenter_id = $1;

-- source: inline:loadCommenterNames
-- name: InvestigateLoadCommenterNames :many
SELECT display_name, first_seen, last_seen, n
		FROM commenter_names
		WHERE commenter_id = $1
		ORDER BY n DESC, last_seen DESC;

-- source: inline:loadCommenterFlags
-- name: InvestigateLoadCommenterFlags :many
SELECT id, kind, video_id, campaign_id, score, evidence, created_at
		FROM osint_flags
		WHERE commenter_id = $1 AND dismissed_at IS NULL
		ORDER BY created_at DESC;

-- source: inline:loadCommenterCampaigns
-- name: InvestigateLoadCommenterCampaigns :many
SELECT DISTINCT camp.id, camp.kind, camp.normalized_text, camp.first_seen, camp.last_seen,
		       camp.comment_count, camp.commenter_count, camp.video_count, camp.evidence
		FROM campaigns camp
		JOIN campaign_members cm ON cm.campaign_id = camp.id
		JOIN video_comments vc ON vc.id = cm.comment_id
		WHERE vc.commenter_id = $1
		ORDER BY camp.last_seen DESC
		LIMIT 50;

-- source: inline:loadStyleSuggestions
-- name: InvestigateLoadStyleSuggestions :many
SELECT cl.a_id, cl.b_id, cl.score, cl.evidence,
		       o.id, o.display_name
		FROM commenter_links cl
		JOIN commenters o ON o.id = CASE WHEN cl.a_id = $1 THEN cl.b_id ELSE cl.a_id END
		WHERE (cl.a_id = $1 OR cl.b_id = $1) AND cl.kind = 'style'
		ORDER BY cl.score DESC, cl.created_at DESC
		LIMIT 40;

-- source: inline:loadCommenterComments
-- name: InvestigateLoadCommenterComments :many
SELECT c.video_id, COALESCE(v.title, ''), COALESCE(c.text, ''),
		       COALESCE(c.published_at, c.created_at)
		FROM video_comments c
		JOIN videos v ON v.id = c.video_id
		WHERE c.commenter_id = $1
		ORDER BY c.published_at DESC NULLS LAST, c.created_at DESC
		LIMIT $2;

-- source: inline:loadCampaignDetail
-- name: InvestigateLoadCampaignDetail :one
SELECT id, kind, normalized_text, first_seen, last_seen,
		       comment_count, commenter_count, video_count, evidence
		FROM campaigns WHERE id = $1;

-- source: inline:loadCampaignDetail
-- name: InvestigateLoadCampaignDetail2 :many
SELECT vc.video_id, COALESCE(v.title, ''), COALESCE(vc.text, ''),
		       COALESCE(vc.author, ''), vc.commenter_id,
		       COALESCE(vc.published_at, vc.created_at)
		FROM campaign_members cm
		JOIN video_comments vc ON vc.id = cm.comment_id
		JOIN videos v ON v.id = vc.video_id
		WHERE cm.campaign_id = $1
		ORDER BY vc.published_at DESC NULLS LAST
		LIMIT 100;

-- source: inline:loadInvestigateGraphEdges
-- name: InvestigateLoadInvestigateGraphEdges :many
SELECT cl.a_id, cl.b_id, cl.kind,
			       COALESCE(NULLIF(a.display_name, ''), a.author_id),
			       COALESCE(NULLIF(b.display_name, ''), b.author_id)
			FROM commenter_links cl
			JOIN commenters a ON a.id = cl.a_id
			JOIN commenters b ON b.id = cl.b_id
			WHERE cl.a_id = ANY($1::uuid[]) OR cl.b_id = ANY($1::uuid[])
			ORDER BY cl.kind, cl.score DESC
			LIMIT 200;

-- source: inline:loadInvestigateGraphEdges
-- name: InvestigateLoadInvestigateGraphEdges2 :many
SELECT DISTINCT cm.campaign_id, cm.commenter_id,
			       COALESCE(NULLIF(c.display_name, ''), c.author_id),
			       COALESCE(NULLIF(camp.normalized_text, ''), camp.kind)
			FROM campaign_members cm
			JOIN commenters c ON c.id = cm.commenter_id
			JOIN campaigns camp ON camp.id = cm.campaign_id
			WHERE cm.campaign_id = ANY($1::uuid[]) AND cm.commenter_id IS NOT NULL
			LIMIT 300;
