-- Queries moved out of internal/speakeridentity/identity.go.
-- The SQL text matches the previous Go statement.

-- source: inline:Save
-- name: IdentitySave :one
SELECT name FROM people WHERE id = $1 AND hidden = false AND merged_into IS NULL;
