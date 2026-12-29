-- Queries moved out of internal/wiki/store.go.
-- The SQL text matches the previous Go statement.

-- source: inline:Put
-- name: StorePut :exec
UPDATE wiki_pages
		SET status = $1, nights = $2, stitch_links = $3, timestamp_count = $4, wiki_link_count = $5
		WHERE tenant_id = $6 AND tree = $7 AND slug = $8;
