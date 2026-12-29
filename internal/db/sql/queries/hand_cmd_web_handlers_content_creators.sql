-- Queries moved out of cmd/web/handlers/content/creators.go.
-- The SQL text matches the previous Go statement.

-- source: inline:HandleCreatorHostSave
-- name: CreatorsHandleCreatorHostSave :one
SELECT EXISTS (SELECT 1 FROM people WHERE creator_id = $1);

-- source: inline:HandleCreatorHostSave
-- name: CreatorsHandleCreatorHostSave2 :exec
INSERT INTO person_shows (show_creator_id, person_id, role)
			VALUES ($1, $2, $3)
			ON CONFLICT DO NOTHING;

-- source: inline:HandleCreatorHostRemove
-- name: CreatorsHandleCreatorHostRemove :exec
DELETE FROM person_shows
			WHERE show_creator_id = $1 AND person_id = $2;

-- source: inline:loadCreatorHosts
-- name: CreatorsLoadCreatorHosts :one
SELECT id, name
		FROM people
		WHERE creator_id = $1
		LIMIT 1;

-- source: inline:listCreatorHostRows
-- name: CreatorsListCreatorHostRows :many
SELECT p.id, p.name, h.role
		FROM person_shows h
		JOIN people p ON p.id = h.person_id
		WHERE h.show_creator_id = $1
		ORDER BY (p.name IS NULL OR btrim(p.name) = '') ASC, lower(btrim(p.name)), p.id;

-- source: inline:listCreatorHostPeople
-- name: CreatorsListCreatorHostPeople :many
SELECT id, name
		FROM people
		WHERE hidden = false AND merged_into IS NULL
		ORDER BY (name IS NULL OR btrim(name) = '') ASC, lower(btrim(name)), id
		LIMIT 200;
