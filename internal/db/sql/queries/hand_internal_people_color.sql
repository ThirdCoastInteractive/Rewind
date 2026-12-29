-- Queries moved out of internal/people/color.go.
-- The SQL text matches the previous Go statement.

-- name: ListAvailablePersonSwatches :many
WITH choices AS (
    SELECT DISTINCT ON (s.family) s.position, s.family, s.color
    FROM person_color_palette s
    WHERE NOT EXISTS (SELECT 1 FROM people p WHERE p.color = s.color)
    ORDER BY s.family, s.position
)
SELECT family, color FROM choices ORDER BY position % 12;

-- name: ReadPersonSwatch :one
SELECT COALESCE(color, '')::text FROM people WHERE id = sqlc.arg(person_id) AND merged_into IS NULL AND NOT hidden;

-- source: inline:SavePersonColor
-- name: ColorSavePersonColor :execrows
UPDATE people SET color = $1 WHERE id = $2 AND merged_into IS NULL AND NOT hidden;
