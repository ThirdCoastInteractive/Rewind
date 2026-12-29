-- Queries moved out of cmd/ml/voice_campaign.go.
-- The SQL text matches the previous Go statement.

-- source: inline:planVoiceCampaign
-- name: VoiceCampaignPlanVoiceCampaign :one
SELECT EXISTS(SELECT 1 FROM ml_jobs WHERE video_id=$1 AND kind='voice_match' AND status='succeeded' AND input_hash=$2 AND prompt_version=$3 AND (CASE WHEN checkpoint ? 'voice_campaign_gallery' THEN checkpoint->>'voice_campaign_gallery'=$4 ELSE updated_at>=$5 END));

-- source: inline:voiceCampaignGallery
-- name: VoiceCampaignVoiceCampaignGallery :one
SELECT md5(COALESCE(jsonb_agg(jsonb_build_array(p.id,p.person_id,p.enabled,p.eligibility,p.updated_at,r.id,r.source_fingerprint,r.turn_hash,r.speaker,e.model_fingerprint,e.embedding_index,e.updated_at,i.person_id,st.source_fingerprint,st.turn_hash) ORDER BY p.id,r.id,e.model_fingerprint,e.embedding_index)::text,'')),COALESCE(max(GREATEST(p.updated_at,r.created_at,e.updated_at,i.updated_at,st.updated_at)),'epoch'::timestamptz)
 FROM videos target JOIN voice_profiles p ON p.tenant_id=COALESCE(target.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)
 LEFT JOIN voice_profile_references r ON r.profile_id=p.id
 LEFT JOIN voice_reference_embeddings e ON e.reference_id=r.id
 LEFT JOIN video_speaker_identities i ON i.video_id=r.video_id AND i.source_fingerprint=r.source_fingerprint AND i.turn_hash=r.turn_hash AND i.speaker=r.speaker
 LEFT JOIN speaker_turns st ON st.video_id=r.video_id
 WHERE target.id=$1;
