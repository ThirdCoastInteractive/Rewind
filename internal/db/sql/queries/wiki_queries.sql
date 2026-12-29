-- name: GetWikiPage :one
SELECT * FROM wiki_pages
WHERE tenant_id = sqlc.arg(tenant_id) AND tree = sqlc.arg(tree) AND slug = sqlc.arg(slug);

-- name: ListWikiPages :many
SELECT * FROM wiki_pages
WHERE tenant_id = sqlc.arg(tenant_id)
  AND (sqlc.arg(tree)::text = '' OR tree = sqlc.arg(tree))
  AND status <> 'archived'
  AND NOT hidden
ORDER BY tree, slug;

-- name: ListWikiPagesForCreator :many
SELECT * FROM wiki_pages
WHERE tenant_id = sqlc.arg(tenant_id) AND creator_id = sqlc.arg(creator_id)
ORDER BY tree, slug;

-- name: ListWikiPagesForChannel :many
SELECT * FROM wiki_pages
WHERE tenant_id = sqlc.arg(tenant_id) AND channel_id = sqlc.arg(channel_id)
ORDER BY tree, slug;

-- name: SearchWikiPages :many
SELECT p.*,
       ts_rank(s.search, websearch_to_tsquery('simple', sqlc.arg(query)))::float8 AS rank
FROM wiki_pages p
JOIN wiki_search s ON s.tenant_id = p.tenant_id AND s.tree = p.tree AND s.slug = p.slug
WHERE s.search @@ websearch_to_tsquery('simple', sqlc.arg(query))
  AND p.tenant_id = sqlc.arg(tenant_id)
  AND (sqlc.arg(tree)::text = '' OR p.tree = sqlc.arg(tree))
  AND p.status <> 'archived'
ORDER BY rank DESC, p.updated_at DESC
LIMIT sqlc.arg(page_limit);

-- name: InsertWikiPage :one
INSERT INTO wiki_pages (
    tenant_id, tree, slug, title, body, revision, creator_id, channel_id, updated_by
) VALUES (
    sqlc.arg(tenant_id), sqlc.arg(tree),
    sqlc.arg(slug),
    sqlc.arg(title),
    sqlc.arg(body),
    1,
    sqlc.narg(creator_id),
    sqlc.narg(channel_id),
    sqlc.arg(updated_by)
)
RETURNING *;

-- name: UpdateWikiPage :one
UPDATE wiki_pages
SET title = sqlc.arg(title),
    body = sqlc.arg(body),
    revision = revision + 1,
    creator_id = sqlc.narg(creator_id),
    channel_id = sqlc.narg(channel_id),
    updated_by = sqlc.arg(updated_by),
    updated_at = NOW()
WHERE tree = sqlc.arg(tree)
  AND tenant_id = sqlc.arg(tenant_id)
  AND slug = sqlc.arg(slug)
  AND revision = sqlc.arg(expected_revision)
RETURNING *;

-- name: InsertWikiRevision :one
INSERT INTO wiki_revisions (
    tenant_id, tree, slug, revision, title, body, diff, summary,
    actor_kind, actor_id, user_id, session_id,
    client_name, client_version, token_name
) VALUES (
    sqlc.arg(tenant_id), sqlc.arg(tree),
    sqlc.arg(slug),
    sqlc.arg(revision),
    sqlc.arg(title),
    sqlc.arg(body),
    sqlc.arg(diff),
    sqlc.arg(summary),
    sqlc.arg(actor_kind),
    sqlc.arg(actor_id),
    sqlc.narg(user_id),
    sqlc.arg(session_id),
    sqlc.arg(client_name),
    sqlc.arg(client_version),
    sqlc.arg(token_name)
)
RETURNING *;

-- name: ListWikiRevisions :many
SELECT * FROM wiki_revisions
WHERE tree = sqlc.arg(tree) AND slug = sqlc.arg(slug)
  AND tenant_id = sqlc.arg(tenant_id)
ORDER BY revision DESC;

-- name: GetWikiRevision :one
SELECT * FROM wiki_revisions
WHERE tenant_id = sqlc.arg(tenant_id) AND tree = sqlc.arg(tree) AND slug = sqlc.arg(slug) AND revision = sqlc.arg(revision);

-- name: DeleteWikiLinksForPage :exec
DELETE FROM wiki_links
WHERE tenant_id = sqlc.arg(tenant_id)
  AND from_tree = sqlc.arg(tree) AND from_slug = sqlc.arg(slug);

-- name: InsertWikiLink :exec
INSERT INTO wiki_links (tenant_id, from_tree, from_slug, to_tree, to_slug)
VALUES (sqlc.arg(tenant_id), sqlc.arg(from_tree), sqlc.arg(from_slug), sqlc.arg(to_tree), sqlc.arg(to_slug))
ON CONFLICT DO NOTHING;

-- name: ListWikiBacklinks :many
SELECT p.tree, p.slug, p.title, p.revision, p.updated_at
FROM wiki_links l
JOIN wiki_pages p ON p.tenant_id = l.tenant_id AND p.tree = l.from_tree AND p.slug = l.from_slug
WHERE l.tenant_id = sqlc.arg(tenant_id) AND l.to_tree = sqlc.arg(tree) AND l.to_slug = sqlc.arg(slug)
ORDER BY p.tree, p.slug;

-- name: ListWikiLinksFromPage :many
SELECT to_tree, to_slug
FROM wiki_links
WHERE tenant_id = sqlc.arg(tenant_id) AND from_tree = sqlc.arg(tree) AND from_slug = sqlc.arg(slug)
ORDER BY to_tree, to_slug;

-- name: ListWikiLinks :many
SELECT from_tree, from_slug, to_tree, to_slug
FROM wiki_links
WHERE tenant_id = sqlc.arg(tenant_id)
ORDER BY from_tree, from_slug, to_tree, to_slug;

-- Special-page reports. btrim is trim() of spaces. The caller caps page_limit.

-- name: ListWikiEmptyPages :many
SELECT tree, slug, title, revision, updated_at
FROM wiki_pages
WHERE tenant_id = sqlc.arg(tenant_id)
  AND btrim(body) = ''
ORDER BY tree, slug
LIMIT sqlc.arg(page_limit);

-- name: ListWikiShortPages :many
SELECT tree, slug, title, revision, updated_at, char_length(body)::int AS metric
FROM wiki_pages
WHERE tenant_id = sqlc.arg(tenant_id)
  AND btrim(body) <> ''
  AND char_length(body) < 400
ORDER BY char_length(body), tree, slug
LIMIT sqlc.arg(page_limit);

-- name: ListWikiLongPages :many
SELECT tree, slug, title, revision, updated_at, char_length(body)::int AS metric
FROM wiki_pages
WHERE tenant_id = sqlc.arg(tenant_id)
ORDER BY char_length(body) DESC, tree, slug
LIMIT sqlc.arg(page_limit);

-- name: ListWikiDeadEndPages :many
SELECT p.tree, p.slug, p.title, p.revision, p.updated_at
FROM wiki_pages p
WHERE p.tenant_id = sqlc.arg(tenant_id)
  AND NOT EXISTS (
    SELECT 1 FROM wiki_links l
    WHERE l.tenant_id = p.tenant_id
      AND l.from_tree = p.tree
      AND l.from_slug = p.slug
  )
ORDER BY p.tree, p.slug
LIMIT sqlc.arg(page_limit);

-- name: ListWikiOrphanedPages :many
SELECT p.tree, p.slug, p.title, p.revision, p.updated_at
FROM wiki_pages p
WHERE p.tenant_id = sqlc.arg(tenant_id)
  AND NOT EXISTS (
    SELECT 1 FROM wiki_links l
    WHERE l.tenant_id = p.tenant_id
      AND l.to_tree = p.tree
      AND l.to_slug = p.slug
      AND (l.from_tree <> p.tree OR l.from_slug <> p.slug)
  )
ORDER BY p.tree, p.slug
LIMIT sqlc.arg(page_limit);

-- name: ListWikiWantedPages :many
SELECT l.to_tree AS tree,
       l.to_slug AS slug,
       ''::text AS title,
       0::int AS revision,
       COUNT(*)::int AS metric
FROM wiki_links l
WHERE l.tenant_id = sqlc.arg(tenant_id)
  AND NOT EXISTS (
    SELECT 1 FROM wiki_pages p
    WHERE p.tenant_id = l.tenant_id
      AND p.tree = l.to_tree
      AND p.slug = l.to_slug
  )
GROUP BY l.to_tree, l.to_slug
ORDER BY metric DESC, l.to_tree, l.to_slug
LIMIT sqlc.arg(page_limit);

-- name: ListWikiFewestRevisionPages :many
SELECT tree, slug, title, revision, updated_at
FROM wiki_pages
WHERE tenant_id = sqlc.arg(tenant_id)
ORDER BY revision, tree, slug
LIMIT sqlc.arg(page_limit);

-- name: ListWikiStalePages :many
SELECT tree, slug, title, revision, updated_at
FROM wiki_pages
WHERE tenant_id = sqlc.arg(tenant_id)
ORDER BY updated_at, tree, slug
LIMIT sqlc.arg(page_limit);

-- name: ListWikiPagesWithoutTopicLink :many
SELECT p.tree, p.slug, p.title, p.revision, p.updated_at
FROM wiki_pages p
WHERE p.tenant_id = sqlc.arg(tenant_id)
  AND p.tree <> 'topic'
  AND NOT EXISTS (
    SELECT 1 FROM wiki_links l
    WHERE l.tenant_id = p.tenant_id
      AND l.from_tree = p.tree
      AND l.from_slug = p.slug
      AND l.to_tree = 'topic'
  )
ORDER BY p.tree, p.slug
LIMIT sqlc.arg(page_limit);

-- name: ListWikiAllPages :many
SELECT tree, slug, title, revision, updated_at
FROM wiki_pages
WHERE tenant_id = sqlc.arg(tenant_id)
  AND status <> 'archived'
  AND NOT hidden
  AND (sqlc.arg(tree)::text = '' OR tree = sqlc.arg(tree))
  AND (
    sqlc.arg(from_tree)::text = ''
    OR tree > sqlc.arg(from_tree)::text
    OR (tree = sqlc.arg(from_tree)::text AND slug > sqlc.arg(from_slug)::text)
  )
ORDER BY tree, slug
LIMIT sqlc.arg(page_limit);

-- name: ListWikiPagesByPrefix :many
SELECT tree, slug, title, revision, updated_at
FROM wiki_pages
WHERE tenant_id = sqlc.arg(tenant_id)
  AND (sqlc.arg(tree)::text = '' OR tree = sqlc.arg(tree))
  AND slug LIKE sqlc.arg(pattern)
ORDER BY tree, slug
LIMIT sqlc.arg(page_limit);

-- name: ListWikiMostLinkedPages :many
SELECT p.tree, p.slug, p.title, p.revision, p.updated_at,
       COUNT(*)::int AS metric
FROM wiki_pages p
JOIN wiki_links l
  ON l.tenant_id = p.tenant_id
 AND l.to_tree = p.tree
 AND l.to_slug = p.slug
 AND (l.from_tree <> p.tree OR l.from_slug <> p.slug)
WHERE p.tenant_id = sqlc.arg(tenant_id)
GROUP BY p.tenant_id, p.tree, p.slug, p.title, p.revision, p.updated_at
ORDER BY metric DESC, p.tree, p.slug
LIMIT sqlc.arg(page_limit);

-- name: ListWikiNewPages :many
SELECT p.tree, p.slug, p.title, p.revision, r.created_at
FROM wiki_pages p
JOIN wiki_revisions r
  ON r.tenant_id = p.tenant_id
 AND r.tree = p.tree
 AND r.slug = p.slug
 AND r.revision = 1
WHERE p.tenant_id = sqlc.arg(tenant_id)
ORDER BY r.created_at DESC, p.tree, p.slug
LIMIT sqlc.arg(page_limit);

-- name: ListWikiRevisionLog :many
SELECT r.tree,
       r.slug,
       p.title,
       r.revision,
       r.created_at,
       r.summary,
       r.actor_kind,
       r.actor_id
FROM wiki_revisions r
JOIN wiki_pages p
  ON p.tenant_id = r.tenant_id
 AND p.tree = r.tree
 AND p.slug = r.slug
WHERE r.tenant_id = sqlc.arg(tenant_id)
  AND (
    sqlc.arg(actor)::text = ''
    OR strpos(lower(r.actor_id), lower(sqlc.arg(actor)::text)) > 0
  )
ORDER BY r.created_at DESC, r.tree, r.slug, r.revision DESC
LIMIT sqlc.arg(page_limit);

-- name: ListWikiWhatLinksHere :many
SELECT p.tree, p.slug, p.title, p.revision, p.updated_at
FROM wiki_links l
JOIN wiki_pages p
  ON p.tenant_id = l.tenant_id
 AND p.tree = l.from_tree
 AND p.slug = l.from_slug
WHERE l.tenant_id = sqlc.arg(tenant_id)
  AND l.to_tree = sqlc.arg(tree)
  AND l.to_slug = sqlc.arg(slug)
ORDER BY p.tree, p.slug
LIMIT sqlc.arg(page_limit);

-- name: GetRandomWikiPage :one
SELECT tree, slug
FROM wiki_pages
WHERE tenant_id = sqlc.arg(tenant_id)
  AND status <> 'archived'
  AND NOT hidden
ORDER BY random()
LIMIT 1;

-- name: WikiSpecialStats :one
SELECT
    (SELECT count(*)::bigint FROM wiki_pages p WHERE p.tenant_id = sqlc.arg(scope_tenant) AND p.status <> 'archived' AND NOT p.hidden) AS pages,
    (SELECT count(*)::bigint FROM wiki_pages p WHERE p.tenant_id = sqlc.arg(scope_tenant) AND p.tree = 'creator' AND p.status <> 'archived' AND NOT p.hidden) AS creator_pages,
    (SELECT count(*)::bigint FROM wiki_pages p WHERE p.tenant_id = sqlc.arg(scope_tenant) AND p.tree = 'channel' AND p.status <> 'archived' AND NOT p.hidden) AS channel_pages,
    (SELECT count(*)::bigint FROM wiki_pages p WHERE p.tenant_id = sqlc.arg(scope_tenant) AND p.tree = 'clipping' AND p.status <> 'archived' AND NOT p.hidden) AS clipping_pages,
    (SELECT count(*)::bigint FROM wiki_pages p WHERE p.tenant_id = sqlc.arg(scope_tenant) AND p.tree = 'topic' AND p.status <> 'archived' AND NOT p.hidden) AS topic_pages,
    (SELECT count(*)::bigint FROM wiki_revisions r WHERE r.tenant_id = sqlc.arg(scope_tenant)) AS revisions,
    (SELECT count(*)::bigint FROM wiki_links l WHERE l.tenant_id = sqlc.arg(scope_tenant)) AS links,
    (SELECT count(*)::bigint FROM wiki_pages p WHERE p.tenant_id = sqlc.arg(scope_tenant) AND btrim(p.body) = '') AS empty_pages,
    (SELECT count(*)::bigint FROM wiki_pages p
        WHERE p.tenant_id = sqlc.arg(scope_tenant)
          AND NOT EXISTS (
            SELECT 1 FROM wiki_links l
            WHERE l.tenant_id = p.tenant_id
              AND l.from_tree = p.tree
              AND l.from_slug = p.slug
          )) AS dead_end_pages,
    (SELECT count(*)::bigint FROM wiki_pages p
        WHERE p.tenant_id = sqlc.arg(scope_tenant)
          AND NOT EXISTS (
            SELECT 1 FROM wiki_links l
            WHERE l.tenant_id = p.tenant_id
              AND l.to_tree = p.tree
              AND l.to_slug = p.slug
              AND (l.from_tree <> p.tree OR l.from_slug <> p.slug)
          )) AS orphaned_pages,
    (SELECT count(*)::bigint FROM (
        SELECT l.to_tree, l.to_slug
        FROM wiki_links l
        WHERE l.tenant_id = sqlc.arg(scope_tenant)
          AND NOT EXISTS (
            SELECT 1 FROM wiki_pages p
            WHERE p.tenant_id = l.tenant_id
              AND p.tree = l.to_tree
              AND p.slug = l.to_slug
          )
        GROUP BY l.to_tree, l.to_slug
    ) AS wanted) AS wanted_pages;
