-- Queries moved out of internal/people/store.go.
-- The SQL text matches the previous Go statement.

-- source: inline:LinkShow
-- name: StoreLinkShow :exec
INSERT INTO person_shows (person_id, show_creator_id, role)
		VALUES ($1, $2, $3)
		ON CONFLICT (person_id, show_creator_id, role) DO NOTHING;

-- source: inline:UnlinkShow
-- name: StoreUnlinkShow :exec
DELETE FROM person_shows
		WHERE person_id = $1 AND show_creator_id = $2 AND role = $3;

-- source: inline:Merge
-- name: StoreMerge :one
SELECT coalesce(title, '')
			FROM wiki_pages
			WHERE tree = $1 AND slug = $2
			LIMIT 1;

-- source: inline:mergeWrite
-- name: StoreMergeWrite :many
UPDATE wiki_pages
		SET status = 'archived', hidden = false
		WHERE tree = $1 AND slug = $2
		RETURNING coalesce(title, '');

-- source: inline:mergeWrite
-- name: StoreMergeWrite2 :one
SELECT coalesce(title, '')
		FROM wiki_pages
		WHERE tree = $1 AND slug = $2
		LIMIT 1;

-- source: inline:mergeWrite
-- name: StoreMergeWrite3 :one
SELECT p.id::text
		FROM people p
		WHERE p.merged_into IS NULL
		  AND NOT p.hidden
		  AND (
		    p.wiki_slug = $1
		    OR EXISTS (
		        SELECT 1 FROM wiki_pages w
		        WHERE w.tree = $2 AND w.slug = $1 AND w.person_id = p.id
		    )
		    OR ($3 <> '' AND lower(btrim(p.name)) = lower(btrim($3)))
		  )
		ORDER BY
		  CASE
		    WHEN p.wiki_slug = $1 THEN 0
		    WHEN EXISTS (
		        SELECT 1 FROM wiki_pages w
		        WHERE w.tree = $2 AND w.slug = $1 AND w.person_id = p.id
		    ) THEN 1
		    ELSE 2
		  END,
		  p.created_at
		LIMIT 1;

-- source: inline:mergeWrite
-- name: StoreMergeWrite4 :one
SELECT id::text FROM people
		WHERE id = $1 AND merged_into IS NULL AND NOT hidden
		FOR UPDATE;

-- source: inline:mergeWrite
-- name: StoreMergeWrite5 :exec
UPDATE people
		SET wiki_slug = CASE
		        WHEN coalesce(wiki_slug, '') = '' OR wiki_slug = $2 THEN $3
		        ELSE wiki_slug
		    END,
		    wiki_tree = coalesce(wiki_tree, 'creator')
		WHERE id = $1 AND merged_into IS NULL;

-- source: inline:mergeWrite
-- name: StoreMergeWrite6 :exec
UPDATE wiki_pages
		SET person_id = $1
		WHERE tree = $2 AND slug = $3 AND (person_id IS NULL OR person_id = $1);

-- source: inline:requirePersonAndShow
-- name: StoreRequirePersonAndShow :one
SELECT
			EXISTS (SELECT 1 FROM people WHERE people.id = $1 AND merged_into IS NULL AND NOT hidden),
			EXISTS (SELECT 1 FROM creators WHERE creators.id = $2);
