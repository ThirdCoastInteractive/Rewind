-- Queries moved out of internal/wiki/list.go.
-- The SQL text matches the previous Go statement.

-- source: inline:TreeCounts
-- name: ListTreeCounts :many
SELECT tree, status, count(*)
		FROM wiki_pages
		WHERE tenant_id = $1 AND NOT hidden
		GROUP BY tree, status;

-- source: inline:StubExamples
-- name: ListStubExamples :many
SELECT title FROM wiki_pages
		WHERE tenant_id = $1 AND tree = $2 AND status = 'stub' AND NOT hidden
		ORDER BY (title ~ '^[0-9]') DESC, lower(title) ASC
		LIMIT $3;

-- source: inline:LoadHome
-- name: ListLoadHome :many
SELECT split_part(slug, '/', 1) AS root, count(*)
		FROM wiki_pages
		WHERE tenant_id = $1 AND tree = 'clipping' AND status <> 'archived' AND NOT hidden
		GROUP BY 1
		ORDER BY count(*) DESC, root ASC
		LIMIT 24;

-- source: inline:LoadHome
-- name: ListLoadHome2 :one
SELECT count(*) FROM wiki_pages
		WHERE tenant_id = $1 AND tree = 'topic' AND weak_count > 0
		  AND status <> 'archived' AND NOT hidden;
