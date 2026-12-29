-- Queries moved out of internal/topics/retire.go.
-- The SQL text matches the previous Go statement.

-- source: tombstoneRetiredSlugsSQL
-- name: TombstoneRetiredSlugs :exec
INSERT INTO topic_tombstones (tenant_id, key, slug, reason)
SELECT $1, slug, slug, $3
FROM unnest($2::text[]) AS slug
WHERE slug <> ''
ON CONFLICT (tenant_id, key) DO NOTHING;

-- source: tombstoneRetiredAliasesSQL
-- name: TombstoneRetiredAliases :exec
INSERT INTO topic_tombstones (tenant_id, key, slug, reason)
SELECT a.tenant_id, a.alias_norm, a.topic_slug, $3
FROM topic_aliases a
WHERE a.tenant_id = $1
  AND a.topic_slug = ANY($2::text[])
  AND a.alias_norm <> ''
ON CONFLICT (tenant_id, key) DO NOTHING;
