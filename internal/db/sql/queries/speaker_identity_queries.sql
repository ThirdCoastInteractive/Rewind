-- name: ListVideoSpeakerIdentities :many
SELECT i.speaker, i.display_name, i.creator_id,
       c.name AS creator_name,
       i.person_id,
       pe.name AS person_name,
       i.wiki_tenant_id, i.wiki_tree, i.wiki_slug,
       p.title AS wiki_title
FROM video_speaker_identities i
LEFT JOIN creators c ON c.id = i.creator_id
LEFT JOIN people pe ON pe.id = i.person_id
LEFT JOIN wiki_pages p ON p.tenant_id = i.wiki_tenant_id
    AND p.tree = i.wiki_tree AND p.slug = i.wiki_slug
WHERE i.video_id = sqlc.arg(video_id)
  AND i.source_fingerprint = sqlc.arg(source_fingerprint)
  AND i.turn_hash = sqlc.arg(turn_hash)
ORDER BY i.speaker;

-- name: LockSpeakerIdentityTurns :one
SELECT source_fingerprint, turn_hash, turns
FROM speaker_turns
WHERE video_id = sqlc.arg(video_id)
FOR UPDATE;

-- name: LockSpeakerIdentityVideoTenant :one
SELECT COALESCE(tenant_id, '00000000-0000-0000-0000-000000000000'::uuid)
FROM videos
WHERE id = sqlc.arg(video_id) AND deleted_at IS NULL
FOR UPDATE;

-- name: UpsertVideoSpeakerIdentity :exec
INSERT INTO video_speaker_identities (
    video_id, source_fingerprint, turn_hash, speaker, display_name,
    creator_id, wiki_tenant_id, wiki_tree, wiki_slug, actor_id, person_id, updated_at
) VALUES (
    sqlc.arg(video_id), sqlc.arg(source_fingerprint), sqlc.arg(turn_hash),
    sqlc.arg(speaker), sqlc.arg(display_name), sqlc.narg(creator_id),
    sqlc.narg(wiki_tenant_id), sqlc.narg(wiki_tree), sqlc.narg(wiki_slug),
    sqlc.arg(actor_id), sqlc.narg(person_id), NOW()
)
ON CONFLICT (video_id, source_fingerprint, turn_hash, speaker) DO UPDATE SET
    display_name = EXCLUDED.display_name,
    creator_id = EXCLUDED.creator_id,
    wiki_tenant_id = EXCLUDED.wiki_tenant_id,
    wiki_tree = EXCLUDED.wiki_tree,
    wiki_slug = EXCLUDED.wiki_slug,
    actor_id = EXCLUDED.actor_id,
    person_id = EXCLUDED.person_id,
    updated_at = NOW();

-- name: GetSpeakerIdentityVideoTenant :one
SELECT COALESCE(tenant_id, '00000000-0000-0000-0000-000000000000'::uuid) AS tenant_id
FROM videos WHERE id = sqlc.arg(video_id);

-- name: GetSpeakerIdentityCreator :one
SELECT id FROM creators WHERE id = sqlc.arg(id);

-- name: GetSpeakerIdentityWikiPage :one
SELECT p.tenant_id, p.creator_id
FROM wiki_pages p
WHERE p.tenant_id = sqlc.arg(tenant_id)
  AND p.tree = sqlc.arg(tree)
  AND p.slug = sqlc.arg(slug);
