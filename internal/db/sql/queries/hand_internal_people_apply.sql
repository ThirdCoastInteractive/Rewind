-- Queries moved out of internal/people/apply.go.
-- The SQL text matches the previous Go statement.

-- source: inline:createStubPage
-- name: ApplyCreateStubPage :one
SELECT EXISTS (SELECT 1 FROM wiki_pages WHERE tree = $1 AND slug = $2);
