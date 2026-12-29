-- Queries moved out of internal/voicematch/enrollment_preview.go.
-- The SQL text matches the previous Go statement.

-- source: inline:PrepareEnrollment
-- name: EnrollmentPreviewPrepareEnrollment :one
SELECT i.person_id, st.turns, COALESCE(v.duration_seconds,0)::double precision,
       EXISTS(SELECT 1 FROM voice_profiles p JOIN voice_profile_references r ON r.profile_id=p.id
              WHERE p.person_id=i.person_id AND p.tenant_id=COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)
                AND r.video_id=v.id AND r.source_fingerprint=st.source_fingerprint AND r.turn_hash=st.turn_hash AND r.speaker=i.speaker
                AND r.sample_start_seconds=$6 AND r.sample_end_seconds=$7)
FROM video_speaker_identities i JOIN videos v ON v.id=i.video_id AND v.deleted_at IS NULL
JOIN speaker_turns st ON st.video_id=i.video_id AND st.source_fingerprint=i.source_fingerprint AND st.turn_hash=i.turn_hash
WHERE i.video_id=$1 AND i.source_fingerprint=$2 AND i.turn_hash=$3 AND i.speaker=$4
  AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$5;
