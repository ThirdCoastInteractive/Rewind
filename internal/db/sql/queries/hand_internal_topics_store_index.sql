-- Queries moved out of internal/topics/store_index.go.
-- The SQL text matches the previous Go statement.

-- source: inline:EnsureWrittenTopic
-- name: StoreIndexEnsureWrittenTopic :exec
UPDATE topics
		SET origin = 'person'
		WHERE tenant_id = $1 AND slug = $2
		  AND origin IS DISTINCT FROM 'wiki'
		  AND origin IS DISTINCT FROM 'person';

-- source: inline:ListTags
-- name: StoreIndexListTags :many
SELECT g.slug, g.title, g.moment_count, g.channel_count, g.last_moment_at,
		       EXISTS (
		           SELECT 1 FROM topic_tombstones t
		           WHERE t.tenant_id = g.tenant_id AND t.slug = g.slug
		       ),
		       COALESCE(w.status, '')
		FROM topic_tag_summary g
		LEFT JOIN wiki_pages w
		  ON w.tenant_id = g.tenant_id AND w.tree = 'topic' AND w.slug = g.slug
		WHERE g.tenant_id = $1
		ORDER BY g.moment_count DESC, g.slug
		LIMIT $2;

-- source: inline:touchTag
-- name: StoreIndexTouchTag :exec
INSERT INTO topic_tags (tenant_id, slug, title, moment_count, channel_count, updated_at)
		VALUES ($1, $2, $3, 0, 0, NOW())
		ON CONFLICT (tenant_id, slug) DO UPDATE SET
		    title = CASE WHEN topic_tags.title = '' THEN EXCLUDED.title ELSE topic_tags.title END;

-- source: inline:loadTag
-- name: StoreIndexLoadTag :one
SELECT slug, title, moment_count, channel_count, last_moment_at
		FROM topic_tags
		WHERE tenant_id = $1 AND slug = $2;

-- source: inline:boundSlugs
-- name: StoreIndexBoundSlugs :many
SELECT topic_slug FROM context_window_topics
		WHERE tenant_id = $1 AND window_id = $2;

-- source: inline:tombstoneArchived
-- name: StoreIndexTombstoneArchived :exec
INSERT INTO topic_tombstones (tenant_id, key, slug, reason)
		SELECT wiki_pages.tenant_id, wiki_pages.slug, wiki_pages.slug, 'archived'
		FROM wiki_pages
		WHERE wiki_pages.tenant_id = $1 AND wiki_pages.tree = 'topic' AND wiki_pages.status = 'archived'
		ON CONFLICT (tenant_id, key) DO NOTHING;

-- source: inline:tombstoneArchived
-- name: StoreIndexTombstoneArchived2 :exec
INSERT INTO topic_tombstones (tenant_id, key, slug, reason)
		SELECT a.tenant_id, a.alias_norm, a.topic_slug, 'archived'
		FROM topic_aliases a
		JOIN wiki_pages w
		  ON w.tenant_id = a.tenant_id AND w.tree = 'topic' AND w.slug = a.topic_slug
		 AND w.status = 'archived'
		WHERE a.tenant_id = $1 AND a.alias_norm <> ''
		ON CONFLICT (tenant_id, key) DO NOTHING;

-- source: inline:promoteReady
-- name: StoreIndexPromoteReady :many
SELECT slug, title, moment_count, channel_count
		FROM topic_tag_summary
		WHERE tenant_id = $1 AND moment_count >= $2 AND channel_count >= $3
		ORDER BY slug;

-- source: inline:pageStatus
-- name: StoreIndexPageStatus :one
SELECT status FROM wiki_pages
		WHERE tenant_id = $1 AND tree = 'topic' AND slug = $2;

-- source: inline:isTombstoned
-- name: StoreIndexIsTombstoned :one
SELECT 1 FROM topic_tombstones
		WHERE tenant_id = $1 AND (key = $2 OR slug = $2)
		LIMIT 1;

-- source: inline:writeTombstone
-- name: StoreIndexWriteTombstone :exec
INSERT INTO topic_tombstones (tenant_id, key, slug, reason)
		VALUES ($1, $2, $2, $3)
		ON CONFLICT (tenant_id, key) DO NOTHING;

-- source: inline:writeTombstone
-- name: StoreIndexWriteTombstone2 :exec
INSERT INTO topic_tombstones (tenant_id, key, slug, reason)
		SELECT topic_aliases.tenant_id, topic_aliases.alias_norm, topic_aliases.topic_slug, $3
		FROM topic_aliases
		WHERE topic_aliases.tenant_id = $1 AND topic_aliases.topic_slug = $2 AND topic_aliases.alias_norm <> ''
		ON CONFLICT (tenant_id, key) DO NOTHING;

-- source: inline:lookupTombstone
-- name: StoreIndexLookupTombstone :one
SELECT g.slug, COALESCE(NULLIF(t.title, ''), NULLIF(tags.title, ''), g.slug)
		FROM topic_tombstones g
		LEFT JOIN topics t ON t.tenant_id = g.tenant_id AND t.slug = g.slug
		LEFT JOIN topic_tags tags ON tags.tenant_id = g.tenant_id AND tags.slug = g.slug
		WHERE g.tenant_id = $1 AND g.key = $2;
