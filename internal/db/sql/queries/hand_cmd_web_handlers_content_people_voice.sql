-- Queries moved out of cmd/web/handlers/content/people_voice.go.
-- The SQL text matches the previous Go statement.

-- source: personVoiceChoicesSQL
-- name: PersonVoiceChoices :many
SELECT v.id::text, v.title, i.speaker, st.source_fingerprint, st.turn_hash, st.turns
FROM video_speaker_identities i
JOIN videos v ON v.id=i.video_id AND v.deleted_at IS NULL
JOIN speaker_turns st ON st.video_id=i.video_id AND st.source_fingerprint=i.source_fingerprint AND st.turn_hash=i.turn_hash
WHERE i.person_id=$1 AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$2
ORDER BY v.created_at DESC, v.id, i.speaker LIMIT 100;

-- source: inline:LoadPersonVoicePanels
-- name: PeopleVoiceLoadPersonVoicePanels :many
SELECT p.id::text,p.name FROM people p
WHERE NOT p.hidden AND p.merged_into IS NULL
ORDER BY (p.name IS NULL OR btrim(p.name) = '') ASC, lower(btrim(p.name)),p.id LIMIT 250;

-- source: inline:LoadPersonVoicePanels
-- name: PeopleVoiceLoadPersonVoicePanels2 :many
SELECT id::text,title FROM videos WHERE tenant_id=$1 AND deleted_at IS NULL AND id=ANY($2::uuid[]);

-- source: inline:resolvePersonVoiceSelection
-- name: PeopleVoiceResolvePersonVoiceSelection :one
SELECT v.id::text,i.speaker,st.source_fingerprint,st.turn_hash FROM video_speaker_identities i JOIN videos v ON v.id=i.video_id AND v.deleted_at IS NULL JOIN speaker_turns st ON st.video_id=i.video_id AND st.source_fingerprint=i.source_fingerprint AND st.turn_hash=i.turn_hash WHERE i.video_id=$1 AND i.speaker=$2 AND i.person_id=$3 AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$4;
