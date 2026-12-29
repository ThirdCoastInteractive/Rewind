-- Queries moved out of internal/people/alias.go.
-- The SQL text matches the previous Go statement.

-- source: inline:mutateAlias
-- name: AliasMutateAlias :one
SELECT id::text,name FROM people WHERE id=$1 AND merged_into IS NULL AND NOT hidden FOR UPDATE;

-- source: inline:persistAliases
-- name: AliasPersistAliases :one
SELECT id::text FROM people
		WHERE id = $1 AND merged_into IS NULL AND NOT hidden
		FOR UPDATE;

-- source: inline:replaceAliases
-- name: AliasReplaceAliases :exec
DELETE FROM person_aliases WHERE person_id = $1;

-- source: inline:replaceAliases
-- name: AliasReplaceAliases2 :exec
INSERT INTO person_aliases (person_id, alias, offensive)
			VALUES ($1, $2, $3);

-- source: inline:replaceAliases
-- name: AliasReplaceAliases3 :exec
UPDATE people
		SET aliases = COALESCE(
			(SELECT array_agg(a.alias ORDER BY lower(a.alias), a.alias)
			 FROM person_aliases a
			 WHERE a.person_id = people.id),
			'{}'::text[]
		)
		WHERE id = $1;

-- source: inline:loadAliases
-- name: AliasLoadAliases :one
SELECT COALESCE(
			(SELECT jsonb_agg(jsonb_build_object('name', a.alias, 'offensive', a.offensive)
			                  ORDER BY lower(a.alias), a.alias)
			 FROM person_aliases a
			 WHERE a.person_id = $1),
			'[]'::jsonb
		)::text;
