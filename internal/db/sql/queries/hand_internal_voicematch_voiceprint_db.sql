-- Queries moved out of internal/voicematch/voiceprint_db.go.
-- The SQL text matches the previous Go statement.

-- source: listVoiceprintsSQL
-- name: ListVoiceprints :many
SELECT p.id::text, p.person_id::text, pe.name,
       COALESCE(SUM(e.sample_count), 0)::bigint,
       COALESCE(SUM(e.speech_seconds), 0)::float8,
       p.updated_at
FROM voice_profiles p
JOIN people pe ON pe.id = p.person_id
LEFT JOIN voice_profile_references r ON r.profile_id = p.id
LEFT JOIN voice_reference_embeddings e ON e.reference_id = r.id
WHERE p.person_id IS NOT NULL
GROUP BY p.id, p.person_id, pe.name, p.updated_at
ORDER BY pe.name, p.person_id::text;

-- source: listVoiceprintsByPersonSQL
-- name: ListVoiceprintsByPerson :many
SELECT p.id::text, p.person_id::text, pe.name,
       COALESCE(SUM(e.sample_count), 0)::bigint,
       COALESCE(SUM(e.speech_seconds), 0)::float8,
       p.updated_at
FROM voice_profiles p
JOIN people pe ON pe.id = p.person_id
LEFT JOIN voice_profile_references r ON r.profile_id = p.id
LEFT JOIN voice_reference_embeddings e ON e.reference_id = r.id
WHERE p.person_id = $1
GROUP BY p.id, p.person_id, pe.name, p.updated_at
ORDER BY pe.name, p.person_id::text;

-- source: listVoiceprintVideosSQL
-- name: ListVoiceprintVideos :many
SELECT p.id::text, r.video_id::text
FROM voice_profiles p
JOIN voice_profile_references r ON r.profile_id = p.id
WHERE p.person_id IS NOT NULL;

-- source: listVoiceprintVideosByPersonSQL
-- name: ListVoiceprintVideosByPerson :many
SELECT p.id::text, r.video_id::text
FROM voice_profiles p
JOIN voice_profile_references r ON r.profile_id = p.id
WHERE p.person_id = $1;

-- source: inline:lookupPerson
-- name: VoiceprintDbLookupPerson :one
SELECT name
		FROM people
		WHERE id = $1 AND hidden = false AND merged_into IS NULL;

-- source: inline:lookupPerson
-- name: VoiceprintDbLookupPerson2 :one
SELECT EXISTS (
			SELECT 1 FROM creators c
			WHERE c.id = $1
			  AND NOT EXISTS (SELECT 1 FROM people p WHERE p.creator_id = c.id)
		);

-- source: inline:profileVideos
-- name: VoiceprintDbProfileVideos :one
SELECT id::text FROM voice_profiles
		WHERE tenant_id = $1 AND person_id = $2;

-- source: inline:profileVideos
-- name: VoiceprintDbProfileVideos2 :many
SELECT DISTINCT video_id::text
		FROM voice_profile_references
		WHERE profile_id = $1::uuid;

-- source: inline:speakerScores
-- name: VoiceprintDbSpeakerScores :many
SELECT r.video_id::text, r.speaker, p.id, p.person_id::text, pe.name,
		       e.model_fingerprint, e.vector_json, e.sample_count, e.speech_seconds
		FROM voice_reference_embeddings e
		JOIN voice_profile_references r ON r.id = e.reference_id
		JOIN voice_profiles p ON p.id = r.profile_id
		JOIN people pe ON pe.id = p.person_id
		JOIN videos seed ON seed.id = r.video_id
		WHERE p.person_id IS NOT NULL
		  AND p.enabled
		  AND p.eligibility IN ('public_figure', 'consented')
		  AND COALESCE(seed.tenant_id, '00000000-0000-0000-0000-000000000000'::uuid) = $1;
