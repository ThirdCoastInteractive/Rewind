-- Queries moved out of internal/osint/store.go.
-- The SQL text matches the previous Go statement.

-- source: inline:upsertFlag
-- name: StoreUpsertFlag :exec
INSERT INTO osint_flags (kind, commenter_id, video_id, campaign_id, score, evidence, natural_key)
VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7)
ON CONFLICT (natural_key) WHERE natural_key IS NOT NULL DO NOTHING;

-- source: inline:upsertFlag
-- name: StoreUpsertFlag2 :exec
INSERT INTO osint_flags (kind, commenter_id, video_id, campaign_id, score, evidence)
SELECT $1, $2, $3, $4, $5, $6::jsonb
WHERE NOT EXISTS (
  SELECT 1 FROM osint_flags WHERE osint_flags.evidence->>'natural_key' = $7
);

-- source: inline:upsertCampaign
-- name: StoreUpsertCampaign :one
INSERT INTO campaigns (kind, simhash, normalized_text, first_seen, last_seen, comment_count, commenter_count, video_count, evidence)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::jsonb)
ON CONFLICT (kind, simhash) WHERE kind = 'copypaste'
DO UPDATE SET
  last_seen = GREATEST(campaigns.last_seen, EXCLUDED.last_seen),
  first_seen = LEAST(campaigns.first_seen, EXCLUDED.first_seen),
  comment_count = GREATEST(campaigns.comment_count, EXCLUDED.comment_count),
  commenter_count = GREATEST(campaigns.commenter_count, EXCLUDED.commenter_count),
  video_count = GREATEST(campaigns.video_count, EXCLUDED.video_count),
  evidence = EXCLUDED.evidence,
  normalized_text = EXCLUDED.normalized_text
RETURNING id;

-- source: inline:upsertCampaign
-- name: StoreUpsertCampaign2 :one
SELECT id FROM campaigns WHERE kind = $1 AND simhash = $2 LIMIT 1;

-- source: inline:upsertCampaign
-- name: StoreUpsertCampaign3 :exec
UPDATE campaigns SET
  last_seen = GREATEST(last_seen, $2),
  first_seen = LEAST(first_seen, $3),
  comment_count = GREATEST(comment_count, $4),
  commenter_count = GREATEST(commenter_count, $5),
  video_count = GREATEST(video_count, $6),
  evidence = $7::jsonb,
  normalized_text = $8
WHERE id = $1;

-- source: inline:upsertCampaign
-- name: StoreUpsertCampaign4 :one
INSERT INTO campaigns (kind, simhash, normalized_text, first_seen, last_seen, comment_count, commenter_count, video_count, evidence)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::jsonb)
RETURNING id;

-- source: inline:insertRaidCampaign
-- name: StoreInsertRaidCampaign :one
SELECT id FROM campaigns WHERE kind = 'raid' AND simhash = $1 LIMIT 1;

-- source: inline:insertRaidCampaign
-- name: StoreInsertRaidCampaign2 :exec
UPDATE campaigns SET
  last_seen = GREATEST(last_seen, $2),
  first_seen = LEAST(first_seen, $3),
  comment_count = GREATEST(comment_count, $4),
  commenter_count = GREATEST(commenter_count, $5),
  video_count = 1,
  evidence = $6::jsonb,
  normalized_text = $7
WHERE id = $1;

-- source: inline:insertRaidCampaign
-- name: StoreInsertRaidCampaign3 :one
INSERT INTO campaigns (kind, simhash, normalized_text, first_seen, last_seen, comment_count, commenter_count, video_count, evidence)
VALUES ('raid', $1, $2, $3, $4, $5, $6, 1, $7::jsonb)
RETURNING id;

-- source: inline:addCampaignMember
-- name: StoreAddCampaignMember :exec
INSERT INTO campaign_members (campaign_id, comment_id, commenter_id)
VALUES ($1, $2, $3)
ON CONFLICT DO NOTHING;

-- source: inline:upsertStyleLink
-- name: StoreUpsertStyleLink :exec
INSERT INTO commenter_links (a_id, b_id, kind, score, evidence, created_by)
VALUES ($1, $2, 'style', $3, $4::jsonb, NULL)
ON CONFLICT (a_id, b_id, kind) DO UPDATE SET
  score = EXCLUDED.score,
  evidence = EXCLUDED.evidence;

-- source: inline:upsertStyleLink
-- name: StoreUpsertStyleLink2 :one
SELECT 1 FROM commenter_links WHERE a_id = $1 AND b_id = $2 AND kind = 'style' LIMIT 1;

-- source: inline:upsertStyleLink
-- name: StoreUpsertStyleLink3 :exec
UPDATE commenter_links SET score = $3, evidence = $4::jsonb
WHERE a_id = $1 AND b_id = $2 AND kind = 'style';

-- source: inline:upsertStyleLink
-- name: StoreUpsertStyleLink4 :exec
INSERT INTO commenter_links (a_id, b_id, kind, score, evidence, created_by)
VALUES ($1, $2, 'style', $3, $4::jsonb, NULL);

-- source: inline:userLinkSet
-- name: StoreUserLinkSet :many
SELECT a_id, b_id FROM commenter_links WHERE kind = 'user';

-- source: inline:upsertCommentedByEdge
-- name: StoreUpsertCommentedByEdge :exec
INSERT INTO commenter_edges (from_channel_id, commenter_id, kind, weight, evidence, video_id)
VALUES ($1, $2, 'commented_by', $3, $4::jsonb, $5)
ON CONFLICT (COALESCE(from_channel_id::text, ''), commenter_id, kind) DO UPDATE SET
  weight = GREATEST(commenter_edges.weight, EXCLUDED.weight),
  evidence = EXCLUDED.evidence,
  video_id = COALESCE(EXCLUDED.video_id, commenter_edges.video_id),
  updated_at = NOW();

-- source: inline:updateCommentSimhash
-- name: StoreUpdateCommentSimhash :exec
UPDATE comment_scores SET simhash = $2, scored_at = COALESCE(scored_at, NOW())
WHERE comment_id = $1 AND simhash IS NULL;

-- source: inline:updateCommenterStyle
-- name: StoreUpdateCommenterStyle :exec
UPDATE commenters SET style_features = $2::jsonb, style_n = $3, simhash = $4, updated_at = NOW()
WHERE id = $1;

-- source: inline:updateCommenterStyle
-- name: StoreUpdateCommenterStyle2 :exec
UPDATE commenters SET style_features = $2::jsonb, style_n = $3, updated_at = NOW()
WHERE id = $1;
