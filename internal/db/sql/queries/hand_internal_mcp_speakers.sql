-- Queries moved out of internal/mcp/speakers.go.
-- The SQL text matches the previous Go statement.

-- source: creatorSpeakersSQL
-- name: CreatorSpeakers :many
SELECT i.video_id, i.speaker,
       COALESCE(
           NULLIF(btrim(i.display_name), ''),
           NULLIF(btrim(pe.name), ''),
           NULLIF(btrim(c.name), ''),
           NULLIF(btrim(w.title), ''),
           ''
       ) AS person,
       COALESCE(i.creator_id, pe.creator_id, $1::uuid) AS creator_id,
       i.person_id
FROM video_speaker_identities i
JOIN speaker_turns st
  ON st.video_id = i.video_id
 AND st.source_fingerprint = i.source_fingerprint
 AND st.turn_hash = i.turn_hash
JOIN videos v ON v.id = i.video_id
LEFT JOIN people pe ON pe.id = i.person_id
LEFT JOIN creators c ON c.id = i.creator_id
LEFT JOIN wiki_pages w
  ON w.tenant_id = i.wiki_tenant_id
 AND w.tree = i.wiki_tree
 AND w.slug = i.wiki_slug
WHERE (
      i.creator_id = $1
   OR pe.creator_id = $1
   OR EXISTS (
        SELECT 1 FROM person_shows h
        WHERE h.show_creator_id = $1 AND h.person_id = i.person_id
      )
  )
  AND ($2::uuid IS NULL OR v.tenant_id = $2)
ORDER BY v.upload_date NULLS LAST, i.video_id, i.speaker;

-- source: matchTagPeopleSQL
-- name: MatchTagPeople :many
SELECT p.id::text, p.name
FROM people p
WHERE NOT p.hidden
  AND p.merged_into IS NULL
  AND (
    lower(regexp_replace(btrim(p.name), '[[:space:]]+', ' ', 'g')) = lower(regexp_replace(btrim($1::text), '[[:space:]]+', ' ', 'g'))
    OR EXISTS (
      SELECT 1 FROM person_aliases a
      WHERE a.person_id = p.id
        AND lower(regexp_replace(btrim(a.alias), '[[:space:]]+', ' ', 'g')) = lower(regexp_replace(btrim($1::text), '[[:space:]]+', ' ', 'g'))
    )
  )
ORDER BY lower(p.name), p.id::text;

-- source: inline:lookupTagPerson
-- name: SpeakersLookupTagPerson :one
SELECT name FROM people WHERE id = $1 AND hidden = false AND merged_into IS NULL;
