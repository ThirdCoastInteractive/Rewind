-- Queries moved out of internal/people/home.go.
-- The SQL text matches the previous Go statement.

-- source: inline:SetHomeCreator
-- name: HomeSetHomeCreator :one
SELECT
			EXISTS (SELECT 1 FROM creators WHERE id = $1),
			EXISTS (SELECT 1 FROM person_shows WHERE show_creator_id = $1)
			OR EXISTS (SELECT 1 FROM effective_video_shows WHERE show_creator_id = $1);

-- source: inline:SetHomeCreator
-- name: HomeSetHomeCreator2 :one
SELECT EXISTS (
			SELECT 1 FROM people WHERE id = $1 AND merged_into IS NULL AND NOT hidden
		);

-- source: inline:SetHomeCreator
-- name: HomeSetHomeCreator3 :execrows
UPDATE people AS p
		SET creator_id = $2
		WHERE p.id = $1 AND p.merged_into IS NULL AND NOT p.hidden;
