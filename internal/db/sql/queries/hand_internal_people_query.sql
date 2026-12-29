-- Queries moved out of internal/people/query.go.
-- The SQL text matches the previous Go statement.

-- source: creatorWikiSQL
-- name: CreatorWiki :many
SELECT tree, slug, coalesce(title, ''), coalesce(creator_id::text, ''),
       coalesce(person_id::text, ''), coalesce(status, '')
FROM wiki_pages
WHERE tree = 'creator'
ORDER BY slug;

-- source: inline:Create
-- name: QueryCreate :one
INSERT INTO people (name, aliases, wiki_tree)
		VALUES ($1, '{}', 'creator')
		RETURNING id::text, name, coalesce(wiki_tree, ''), coalesce(wiki_slug, ''),
		          coalesce(creator_id::text, ''), hidden, coalesce(merged_into::text, '');

-- source: inline:Update
-- name: QueryUpdate :one
SELECT id::text,name FROM people WHERE id=$1 AND merged_into IS NULL AND NOT hidden FOR UPDATE;

-- source: inline:Update
-- name: QueryUpdate2 :execrows
UPDATE people
		SET name = $2
		WHERE id = $1 AND merged_into IS NULL AND NOT hidden;

-- source: inline:LinkWiki
-- name: QueryLinkWiki :one
SELECT id::text FROM people
		WHERE id = $1 AND merged_into IS NULL AND NOT hidden;

-- source: inline:LinkWiki
-- name: QueryLinkWiki2 :one
SELECT slug FROM wiki_pages WHERE tree = $1 AND slug = $2;

-- source: inline:LinkWiki
-- name: QueryLinkWiki3 :exec
UPDATE people
		SET wiki_slug = $2,
		    wiki_tree = 'creator'
		WHERE id = $1 AND merged_into IS NULL;

-- source: inline:LinkWiki
-- name: QueryLinkWiki4 :exec
UPDATE wiki_pages
		SET person_id = $1
		WHERE tree = $2 AND slug = $3;
