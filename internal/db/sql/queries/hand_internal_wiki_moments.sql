-- Queries moved out of internal/wiki/moments.go.
-- The SQL text matches the previous Go statement.

-- source: countBoundMomentsSQL
-- name: CountBoundMoments :one
SELECT count(*)
FROM context_window_topics
WHERE tenant_id = $1 AND topic_slug = $2 AND window_id = ANY($3::uuid[]);

-- source: keepMomentsSQL
-- name: KeepMoments :execrows
UPDATE context_window_topics
SET kept = true
WHERE tenant_id = $1 AND topic_slug = $2 AND window_id = ANY($3::uuid[]);

-- source: moveMomentsSQL
-- name: MoveMoments :execrows
UPDATE context_window_topics
SET topic_slug = $3,
    raw = $4,
    match_kind = 'title',
    match_score = 0.92,
    match_reason = 'named in window title',
    suggested_topic = '',
    suggested_label = '',
    kept = false
WHERE tenant_id = $1 AND topic_slug = $2 AND window_id = ANY($5::uuid[]);

-- source: inline:SoftDelete
-- name: MomentsSoftDelete :one
SELECT title, status, revision
		FROM wiki_pages
		WHERE tenant_id = $1 AND tree = $2 AND slug = $3
		FOR UPDATE;

-- source: inline:SoftDelete
-- name: MomentsSoftDelete2 :exec
UPDATE wiki_pages
		SET status = 'archived', hidden = false
		WHERE tenant_id = $1 AND tree = $2 AND slug = $3;

-- source: inline:SoftDelete
-- name: MomentsSoftDelete3 :one
SELECT revision FROM wiki_pages
		WHERE tenant_id = $1 AND tree = $2 AND slug = $3;

-- source: inline:MoveMoments
-- name: MomentsMoveMoments :exec
INSERT INTO topics (tenant_id, slug, title, origin)
		VALUES ($1, $2, $3, 'wiki')
		ON CONFLICT (tenant_id, slug) DO NOTHING;

-- source: inline:MoveMoments
-- name: MomentsMoveMoments2 :exec
DELETE FROM context_window_topics a
		USING context_window_topics b
		WHERE a.tenant_id = b.tenant_id
		  AND a.window_id = b.window_id
		  AND a.tenant_id = $1
		  AND a.topic_slug = $2
		  AND b.topic_slug = $3
		  AND a.window_id = ANY($4::uuid[]);

-- source: inline:noteTx
-- name: MomentsNoteTx :one
UPDATE wiki_pages
		SET revision = revision + 1, updated_at = NOW(), updated_by = $1
		WHERE tenant_id = $2 AND tree = $3 AND slug = $4
		RETURNING revision, title, body;
