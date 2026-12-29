-- Queries moved out of internal/mcp/osint.go.
-- The SQL text matches the previous Go statement.

-- source: inline:getCommenterMCP
-- name: OsintGetCommenterMCP :one
SELECT source, author_id, author_url, display_name, comment_count, first_seen, last_seen, created_at,
       channel_id, style_features, style_n, simhash
FROM commenters WHERE id = $1;

-- source: inline:getCommenterMCP
-- name: OsintGetCommenterMCP2 :one
SELECT COUNT(s.comment_id)::bigint, AVG(s.sentiment)::float8, AVG(s.toxicity)::float8
FROM video_comments c
JOIN comment_scores s ON s.comment_id = c.id
WHERE c.commenter_id = $1;

-- source: inline:listCommenterCommentsMCP
-- name: OsintListCommenterCommentsMCP :many
SELECT c.id, c.video_id, c.author, c.text, v.title, v.uploader
FROM video_comments c
JOIN videos v ON v.id = c.video_id
WHERE c.commenter_id = $1
ORDER BY c.published_at DESC NULLS LAST, c.created_at DESC
LIMIT $2 OFFSET $3;

-- source: inline:listCampaignsMCP
-- name: OsintListCampaignsMCP :many
SELECT id, kind, simhash, normalized_text, first_seen, last_seen, comment_count, commenter_count, video_count, evidence, created_at, updated_at
FROM campaigns
ORDER BY last_seen DESC, created_at DESC
LIMIT $1 OFFSET $2;

-- source: inline:getCampaignMCP
-- name: OsintGetCampaignMCP :many
SELECT id, kind, simhash, normalized_text, first_seen, last_seen, comment_count, commenter_count, video_count, evidence, created_at, updated_at
FROM campaigns WHERE id = $1;

-- source: inline:getVideoCommentToneMCP
-- name: OsintGetVideoCommentToneMCP :one
SELECT COUNT(s.comment_id)::bigint, AVG(s.sentiment)::float8, AVG(s.toxicity)::float8
FROM video_comments c
JOIN comment_scores s ON s.comment_id = c.id
WHERE c.video_id = $1;

-- source: inline:getVideoCommentToneMCP
-- name: OsintGetVideoCommentToneMCP2 :many
SELECT c.id, c.author, c.text, s.sentiment, s.toxicity, s.labels
FROM video_comments c
JOIN comment_scores s ON s.comment_id = c.id
WHERE c.video_id = $1
ORDER BY c.published_at DESC NULLS LAST, c.created_at DESC
LIMIT 10;

-- source: inline:getVideoSpeechToneMCP
-- name: OsintGetVideoSpeechToneMCP :many
SELECT id, set_id, start_ts, end_ts, model_digest, sentiment, toxicity, labels, scored_at
FROM speech_scores
WHERE video_id = $1
ORDER BY start_ts, end_ts, scored_at DESC;

-- source: inline:watchCommenterMCP
-- name: OsintWatchCommenterMCP :exec
INSERT INTO commenter_watchlist (user_id, commenter_id, note)
VALUES ($1, $2, $3)
ON CONFLICT (user_id, commenter_id)
DO UPDATE SET note = EXCLUDED.note;

-- source: inline:unwatchCommenterMCP
-- name: OsintUnwatchCommenterMCP :exec
DELETE FROM commenter_watchlist
WHERE user_id = $1 AND commenter_id = $2;

-- source: inline:dismissOSINTFlagMCP
-- name: OsintDismissOSINTFlagMCP :execrows
UPDATE osint_flags
SET dismissed_at = NOW(), dismissed_by = $1
WHERE id = $2 AND dismissed_at IS NULL;

-- source: inline:assertCommenterLinkMCP
-- name: OsintAssertCommenterLinkMCP :exec
INSERT INTO commenter_links (a_id, b_id, kind, score, evidence, created_by)
VALUES ($1, $2, 'user', 1, $3::jsonb, $4)
ON CONFLICT (a_id, b_id, kind)
DO UPDATE SET
  score = EXCLUDED.score,
  evidence = EXCLUDED.evidence,
  created_by = COALESCE(EXCLUDED.created_by, commenter_links.created_by);

-- source: inline:runEnqueueOSINTJob
-- name: OsintRunEnqueueOSINTJob :one
SELECT (COALESCE(MAX(c.updated_at), 'epoch'::timestamptz)::text || COUNT(*)::text)::text
FROM video_comments c WHERE c.video_id = $1;

-- source: inline:queryCommenterCampaigns
-- name: OsintQueryCommenterCampaigns :many
SELECT DISTINCT camp.id, camp.kind, camp.simhash, camp.normalized_text, camp.first_seen, camp.last_seen,
       camp.comment_count, camp.commenter_count, camp.video_count, camp.evidence, camp.created_at, camp.updated_at
FROM campaigns camp
JOIN campaign_members cm ON cm.campaign_id = camp.id
JOIN video_comments vc ON vc.id = cm.comment_id
WHERE vc.commenter_id = $1
ORDER BY camp.last_seen DESC;

-- source: inline:queryStyleNeighbors
-- name: OsintQueryStyleNeighbors :many
SELECT a_id, b_id, kind, score, evidence, created_at
FROM commenter_links
WHERE (a_id = $1 OR b_id = $1) AND kind = 'style'
ORDER BY score DESC, created_at DESC
LIMIT 20;

-- source: inline:queryCommenterEvidence
-- name: OsintQueryCommenterEvidence :many
SELECT c.id, c.video_id, c.author, c.text, v.title
FROM video_comments c
JOIN videos v ON v.id = c.video_id
WHERE c.commenter_id = $1
ORDER BY c.published_at DESC NULLS LAST, c.created_at DESC
LIMIT $2;
