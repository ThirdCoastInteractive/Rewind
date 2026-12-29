-- Queries moved out of cmd/web/handlers/content/people_quick_name.go.
-- The SQL text matches the previous Go statement.

-- source: inline:handlePersonQuickName
-- name: PeopleQuickNameHandlePersonQuickName :many
SELECT p.id::text,p.name FROM people p
		WHERE p.id<>$2 AND p.merged_into IS NULL AND NOT p.hidden AND btrim(p.name)<>''
		AND (lower(btrim(p.name))=lower($1) OR EXISTS(SELECT 1 FROM person_aliases a WHERE a.person_id=p.id AND lower(btrim(a.alias))=lower($1)))
		ORDER BY p.id LIMIT 20;
