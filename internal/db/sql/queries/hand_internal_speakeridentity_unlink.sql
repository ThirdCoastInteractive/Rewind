-- Queries moved out of internal/speakeridentity/unlink.go.
-- The SQL text matches the previous Go statement.

-- source: listSpeakerMappingsSQL
-- name: ListSpeakerMappings :many
SELECT i.speaker,
       COALESCE(i.person_id::text, ''),
       COALESCE(NULLIF(btrim(pe.name), ''), NULLIF(btrim(i.display_name), ''), '')
FROM video_speaker_identities i
LEFT JOIN people pe ON pe.id = i.person_id
WHERE i.video_id = $1;

-- source: listSpeakerProposalsSQL
-- name: ListSpeakerProposals :many
SELECT speaker, COALESCE(person_id::text, ''), COALESCE(person_name, '')
FROM speaker_match_proposals
WHERE video_id = $1;

-- source: listSpeakerAutoMatchesSQL
-- name: ListSpeakerAutoMatches :many
SELECT m.speaker, COALESCE(p.person_id::text, ''), COALESCE(pe.name, '')
FROM voice_auto_matches m
JOIN voice_profiles p ON p.id = m.profile_id
LEFT JOIN people pe ON pe.id = p.person_id
WHERE m.video_id = $1;

-- source: deleteSpeakerMappingSQL
-- name: DeleteSpeakerMapping :exec
DELETE FROM video_speaker_identities
WHERE video_id = $1 AND lower(btrim(speaker)) = lower(btrim($2));

-- source: deleteSpeakerProposalSQL
-- name: DeleteSpeakerProposal :exec
DELETE FROM speaker_match_proposals
WHERE video_id = $1 AND lower(btrim(speaker)) = lower(btrim($2));

-- source: deleteSpeakerAutoMatchSQL
-- name: DeleteSpeakerAutoMatch :exec
DELETE FROM voice_auto_matches
WHERE video_id = $1 AND lower(btrim(speaker)) = lower(btrim($2));
