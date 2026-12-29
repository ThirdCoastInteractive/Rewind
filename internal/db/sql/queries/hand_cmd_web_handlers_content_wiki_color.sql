-- Person swatches for wiki pages in one tenant.
-- people.wiki_slug is the creator page. wiki_pages.person_id covers the same link when the slug column is empty.

-- name: WikiPersonColorIndex :many
SELECT COALESCE(btrim(page_key), '')::text AS page_key,
       lower(btrim(COALESCE(color, '')))::text AS color
FROM (
    SELECT (COALESCE(NULLIF(btrim(p.wiki_tree), ''), 'creator') || '/' || btrim(p.wiki_slug)) AS page_key,
           p.color AS color
    FROM people p
    WHERE p.merged_into IS NULL
      AND p.hidden = false
      AND p.color IS NOT NULL
      AND btrim(COALESCE(p.wiki_slug, '')) <> ''
    UNION
    SELECT (wp.tree || '/' || wp.slug) AS page_key,
           p.color AS color
    FROM wiki_pages wp
    JOIN people p ON p.id = wp.person_id
    WHERE wp.tenant_id = $1
      AND wp.status <> 'archived'
      AND NOT wp.hidden
      AND p.merged_into IS NULL
      AND p.hidden = false
      AND p.color IS NOT NULL
) pages;
