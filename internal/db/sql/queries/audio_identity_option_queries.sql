-- name: SearchSpeakerIdentityWikiOptions :many
SELECT p.tree, p.slug, p.title
FROM wiki_pages p
WHERE p.tenant_id = sqlc.arg(tenant_id)
  AND (
    (sqlc.arg(query)::text = '' AND p.tree = 'creator')
    OR (
      sqlc.arg(query)::text <> ''
      AND (
        p.title ILIKE '%' || sqlc.arg(query)::text || '%'
        OR p.slug ILIKE '%' || sqlc.arg(query)::text || '%'
      )
    )
    OR (
      sqlc.arg(selected_tree)::text <> ''
      AND p.tree = sqlc.arg(selected_tree)
      AND p.slug = sqlc.arg(selected_slug)
    )
  )
ORDER BY
  CASE WHEN p.tree = sqlc.arg(selected_tree) AND p.slug = sqlc.arg(selected_slug) THEN 0 ELSE 1 END,
  CASE WHEN p.tree = 'creator' THEN 0 ELSE 1 END,
  p.title, p.slug
LIMIT sqlc.arg(page_limit);
