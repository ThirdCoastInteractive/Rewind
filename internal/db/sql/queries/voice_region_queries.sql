-- name: ClearVoiceRegions :exec
DELETE FROM voice_regions WHERE video_id=sqlc.arg(video_id);

-- name: InsertVoiceRegions :exec
INSERT INTO voice_regions(video_id,profile_id,source_fingerprint,turn_hash,model_fingerprint,regions)
VALUES (sqlc.arg(video_id),sqlc.arg(profile_id),sqlc.arg(source_fingerprint),sqlc.arg(turn_hash),sqlc.arg(model_fingerprint),sqlc.arg(regions));

-- name: ListCurrentVoiceRegions :many
SELECT r.regions,p.person_id,pe.name,pe.creator_id,r.created_at,
       ARRAY(SELECT i.speaker FROM video_speaker_identities i WHERE i.video_id=r.video_id
           AND i.source_fingerprint=r.source_fingerprint AND i.turn_hash=r.turn_hash
           AND (i.person_id IS NULL OR i.updated_at>r.created_at)
         UNION SELECT x.speaker FROM speaker_match_rejections x WHERE x.video_id=r.video_id
           AND x.source_fingerprint=r.source_fingerprint AND x.turn_hash=r.turn_hash
           AND x.person_id=p.person_id)::text[] AS blocked
FROM voice_regions r
JOIN videos v ON v.id=r.video_id
JOIN voice_profiles p ON p.id=r.profile_id AND p.tenant_id=coalesce(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)
JOIN people pe ON pe.id=p.person_id AND NOT pe.hidden AND pe.merged_into IS NULL
JOIN speaker_turns st ON st.video_id=v.id AND st.turn_hash=r.turn_hash AND st.source_fingerprint=r.source_fingerprint
WHERE r.video_id=sqlc.arg(video_id) AND r.turn_hash=sqlc.arg(turn_hash) AND r.source_fingerprint=sqlc.arg(source_fingerprint)
AND p.enabled AND p.eligibility IN ('public_figure','consented')
AND EXISTS (
  SELECT 1 FROM voice_profile_references ref
  JOIN videos seed ON seed.id=ref.video_id AND seed.deleted_at IS NULL
  JOIN speaker_turns s ON s.video_id=ref.video_id AND s.turn_hash=ref.turn_hash AND s.source_fingerprint=ref.source_fingerprint
  JOIN video_speaker_identities manual ON manual.video_id=s.video_id AND manual.speaker=ref.speaker
    AND manual.source_fingerprint=s.source_fingerprint AND manual.turn_hash=s.turn_hash AND manual.person_id=p.person_id
  JOIN voice_reference_embeddings e ON e.reference_id=ref.id AND e.model_fingerprint=r.model_fingerprint
  WHERE ref.profile_id=p.id AND ref.video_id<>v.id AND coalesce(seed.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=p.tenant_id
    AND e.sample_count>=3 AND e.speech_seconds>=12
)
ORDER BY p.id;
