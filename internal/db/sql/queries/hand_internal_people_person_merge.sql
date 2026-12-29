-- Queries moved out of internal/people/person_merge.go.
-- The SQL text matches the previous Go statement.

-- source: currentMergeAppearancesSQL
-- name: CurrentMergeAppearances :one
WITH people_set AS (SELECT unnest($1::uuid[]) AS id), matches AS (
 SELECT i.video_id,'manual' AS kind FROM video_speaker_identities i JOIN people_set p ON p.id=i.person_id
 JOIN speaker_turns st ON st.video_id=i.video_id AND st.source_fingerprint=i.source_fingerprint AND st.turn_hash=i.turn_hash
 JOIN videos v ON v.id=i.video_id WHERE COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$2::uuid AND v.deleted_at IS NULL
 UNION ALL
 SELECT m.video_id,'voice' FROM voice_profiles vp JOIN people_set p ON p.id=vp.person_id JOIN voice_auto_matches m ON m.profile_id=vp.id
 JOIN speaker_turns st ON st.video_id=m.video_id AND st.source_fingerprint=m.source_fingerprint AND st.turn_hash=m.turn_hash
 JOIN videos v ON v.id=m.video_id WHERE vp.tenant_id=$2::uuid AND vp.enabled AND vp.eligibility IN ('public_figure','consented')
 AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$2::uuid AND v.deleted_at IS NULL
 AND EXISTS (SELECT 1 FROM voice_profile_references r JOIN voice_profiles rp ON rp.id=r.profile_id
   JOIN speaker_turns rst ON rst.video_id=r.video_id AND rst.source_fingerprint=r.source_fingerprint AND rst.turn_hash=r.turn_hash
   JOIN video_speaker_identities i ON i.video_id=r.video_id AND i.source_fingerprint=r.source_fingerprint AND i.turn_hash=r.turn_hash AND i.speaker=r.speaker
   JOIN videos rv ON rv.id=r.video_id JOIN voice_reference_embeddings e ON e.reference_id=r.id AND e.model_fingerprint=m.model_fingerprint
   WHERE r.profile_id=vp.id AND i.person_id=vp.person_id AND rp.tenant_id=$2::uuid
   AND COALESCE(rv.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$2::uuid AND rv.deleted_at IS NULL
   AND e.sample_count>=3 AND e.speech_seconds>=12)
 AND NOT EXISTS (SELECT 1 FROM video_speaker_identities i WHERE i.video_id=m.video_id AND i.source_fingerprint=m.source_fingerprint AND i.turn_hash=m.turn_hash AND i.speaker=m.speaker)
 AND NOT EXISTS (SELECT 1 FROM speaker_match_rejections x WHERE x.video_id=m.video_id AND x.source_fingerprint=m.source_fingerprint AND x.turn_hash=m.turn_hash AND x.speaker=m.speaker AND x.person_id=vp.person_id)
 UNION ALL
 SELECT s.video_id,'face' FROM face_observations f JOIN people_set p ON p.id=f.person_id JOIN face_index_sets s ON s.id=f.set_id AND s.active AND s.status='succeeded' JOIN videos v ON v.id=s.video_id
 WHERE f.eligible AND NOT f.dismissed AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$2::uuid AND v.deleted_at IS NULL
) SELECT count(DISTINCT video_id) FROM matches;

-- source: inline:MergePeopleBatchConfirm
-- name: PersonMergeMergePeopleBatchConfirm :one
SELECT pg_advisory_xact_lock(74823191);

-- source: inline:MergePeopleBatchConfirm
-- name: PersonMergeMergePeopleBatchConfirm2 :one
SELECT pg_advisory_xact_lock(74823191);

-- source: inline:mergeAliases
-- name: PersonMergeMergeAliases :one
SELECT name FROM people WHERE id=$1;

-- source: inline:mergeShows
-- name: PersonMergeMergeShows :exec
INSERT INTO person_shows(person_id,show_creator_id,role,starts_on,ends_on)
SELECT $2,person_shows.show_creator_id,person_shows.role,person_shows.starts_on,person_shows.ends_on FROM person_shows WHERE person_shows.person_id=$1
ON CONFLICT(person_id,show_creator_id,role) DO UPDATE SET
 starts_on=CASE WHEN person_shows.starts_on IS NULL OR EXCLUDED.starts_on IS NULL THEN NULL ELSE LEAST(person_shows.starts_on,EXCLUDED.starts_on) END,
 ends_on=CASE WHEN person_shows.ends_on IS NULL OR EXCLUDED.ends_on IS NULL THEN NULL ELSE GREATEST(person_shows.ends_on,EXCLUDED.ends_on) END;

-- source: inline:mergeVoiceProfiles
-- name: PersonMergeMergeVoiceProfiles :many
SELECT id,tenant_id,person_id FROM voice_profiles WHERE person_id IN ($1,$2) ORDER BY tenant_id,id FOR UPDATE;

-- source: inline:mergeVoiceProfiles
-- name: PersonMergeMergeVoiceProfiles2 :exec
UPDATE voice_profiles SET person_id=$2 WHERE id=$1;

-- source: inline:mergeVoiceProfiles
-- name: PersonMergeMergeVoiceProfiles3 :exec
UPDATE voice_profiles SET creator_id=COALESCE(voice_profiles.creator_id,(SELECT vp.creator_id FROM voice_profiles vp WHERE vp.id=$2),NULL), updated_at=now() WHERE voice_profiles.id=$1;

-- source: inline:mergeVoiceProfiles
-- name: PersonMergeMergeVoiceProfiles4 :exec
DELETE FROM voice_profiles WHERE id=$1;

-- source: inline:mergeProfileReferences
-- name: PersonMergeMergeProfileReferences :many
SELECT id,video_id,source_fingerprint,turn_hash,speaker,sample_start_seconds,sample_end_seconds,sample_spans FROM voice_profile_references WHERE profile_id=$1 ORDER BY id FOR UPDATE;

-- source: inline:mergeProfileReferences
-- name: PersonMergeMergeProfileReferences2 :one
SELECT id FROM voice_profile_references WHERE profile_id=$1 AND video_id=$2 AND source_fingerprint=$3 AND turn_hash=$4 AND speaker=$5 AND sample_start_seconds=$6 AND sample_end_seconds IS NOT DISTINCT FROM $7;

-- source: inline:mergeProfileReferences
-- name: PersonMergeMergeProfileReferences3 :exec
UPDATE voice_profile_references SET profile_id=$2 WHERE id=$1;

-- source: inline:mergeProfileReferences
-- name: PersonMergeMergeProfileReferences4 :exec
UPDATE voice_profile_references keep SET sample_spans=(
SELECT COALESCE(jsonb_agg(DISTINCT span), '[]'::jsonb)
FROM (SELECT jsonb_array_elements(keep.sample_spans) AS span
      UNION SELECT jsonb_array_elements($2::jsonb) AS span) merged
) WHERE keep.id=$1;

-- source: inline:mergeProfileReferences
-- name: PersonMergeMergeProfileReferences5 :exec
INSERT INTO voice_reference_embeddings(reference_id,model_fingerprint,embedding_index,vector_json,sample_count,speech_seconds,updated_at)
SELECT $2,voice_reference_embeddings.model_fingerprint,voice_reference_embeddings.embedding_index,voice_reference_embeddings.vector_json,voice_reference_embeddings.sample_count,voice_reference_embeddings.speech_seconds,voice_reference_embeddings.updated_at FROM voice_reference_embeddings WHERE voice_reference_embeddings.reference_id=$1
ON CONFLICT(reference_id,model_fingerprint,embedding_index) DO UPDATE SET vector_json=EXCLUDED.vector_json,sample_count=EXCLUDED.sample_count,speech_seconds=EXCLUDED.speech_seconds,updated_at=EXCLUDED.updated_at
WHERE EXCLUDED.updated_at>voice_reference_embeddings.updated_at;

-- source: inline:mergeProfileReferences
-- name: PersonMergeMergeProfileReferences6 :exec
DELETE FROM voice_profile_references WHERE id=$1;

-- source: inline:mergeProfileMatches
-- name: PersonMergeMergeProfileMatches :exec
UPDATE voice_auto_matches keep SET
model_fingerprint=CASE WHEN lose.score>keep.score OR (lose.score=keep.score AND lose.updated_at>keep.updated_at) THEN lose.model_fingerprint ELSE keep.model_fingerprint END,
score=CASE WHEN lose.score>keep.score OR (lose.score=keep.score AND lose.updated_at>keep.updated_at) THEN lose.score ELSE keep.score END,
margin=CASE WHEN lose.score>keep.score OR (lose.score=keep.score AND lose.updated_at>keep.updated_at) THEN lose.margin ELSE keep.margin END,
updated_at=GREATEST(keep.updated_at,lose.updated_at)
FROM voice_auto_matches lose WHERE keep.profile_id=$1 AND lose.profile_id=$2 AND keep.video_id=lose.video_id AND keep.source_fingerprint=lose.source_fingerprint AND keep.turn_hash=lose.turn_hash AND keep.speaker=lose.speaker;

-- source: inline:mergeProfileMatches
-- name: PersonMergeMergeProfileMatches2 :exec
DELETE FROM voice_auto_matches lose USING voice_auto_matches keep WHERE lose.profile_id=$1 AND keep.profile_id=$2 AND keep.video_id=lose.video_id AND keep.source_fingerprint=lose.source_fingerprint AND keep.turn_hash=lose.turn_hash AND keep.speaker=lose.speaker;

-- source: inline:mergeProfileMatches
-- name: PersonMergeMergeProfileMatches3 :exec
UPDATE voice_auto_matches SET profile_id=$2 WHERE profile_id=$1;

-- source: inline:mergePersonRows
-- name: PersonMergeMergePersonRows :exec
UPDATE people p SET representative_id=CASE WHEN EXISTS(
 SELECT 1 FROM face_observations k JOIN face_index_sets ks ON ks.id=k.set_id
 JOIN videos kv ON kv.id=ks.video_id
 WHERE k.id=p.representative_id AND k.person_id=$2 AND k.eligible AND NOT k.dismissed AND ks.active AND ks.status='succeeded' AND kv.deleted_at IS NULL
) THEN p.representative_id ELSE (
 SELECT f.id FROM face_observations f JOIN face_index_sets s ON s.id=f.set_id
 JOIN videos sv ON sv.id=s.video_id
 WHERE f.id=(SELECT people.representative_id FROM people WHERE people.id=$1) AND f.person_id=$1 AND f.eligible AND NOT f.dismissed
 AND s.active AND s.status='succeeded' AND sv.deleted_at IS NULL ORDER BY f.id LIMIT 1) END WHERE p.id=$2;

-- source: inline:mergePersonRows
-- name: PersonMergeMergePersonRows2 :exec
UPDATE video_speaker_identities SET person_id=$2,updated_at=now() WHERE person_id=$1;

-- source: inline:mergePersonRows
-- name: PersonMergeMergePersonRows3 :exec
INSERT INTO face_corrections(video_id,asset_fingerprint,sample_ts,box,person_id,dismissed)
 SELECT s.video_id,s.asset_fingerprint,f.sample_ts,f.box,$2,false FROM face_observations f JOIN face_index_sets s ON s.id=f.set_id
 WHERE f.person_id=$1 AND f.assignment <> 'unassigned' AND NOT f.dismissed AND f.eligible AND s.active AND s.status='succeeded'
 ON CONFLICT(video_id,asset_fingerprint,sample_ts,box) DO UPDATE SET person_id=EXCLUDED.person_id,updated_at=now() WHERE face_corrections.dismissed=false;

-- source: inline:mergePersonRows
-- name: PersonMergeMergePersonRows4 :exec
UPDATE face_observations f SET person_id=$2,assignment='manual' FROM face_index_sets s WHERE s.id=f.set_id AND f.person_id=$1 AND f.assignment <> 'unassigned' AND f.eligible AND NOT f.dismissed AND s.active AND s.status='succeeded';

-- source: inline:mergePersonRows
-- name: PersonMergeMergePersonRows5 :exec
UPDATE face_observations SET person_id=$2 WHERE person_id=$1;

-- source: inline:mergePersonRows
-- name: PersonMergeMergePersonRows6 :exec
UPDATE face_corrections SET person_id=$2,updated_at=now() WHERE person_id=$1;

-- source: inline:mergePersonRows
-- name: PersonMergeMergePersonRows7 :exec
UPDATE voice_campaigns SET state='cancelled',last_error='Person merged into '||$2::text,updated_at=now() WHERE voice_campaigns.person_id=$1 AND voice_campaigns.state IN ('active','paused') AND EXISTS(SELECT 1 FROM voice_campaigns k WHERE k.person_id=$2 AND k.user_id=voice_campaigns.user_id AND k.show_id=voice_campaigns.show_id AND k.state IN ('active','paused'));

-- source: inline:mergePersonRows
-- name: PersonMergeMergePersonRows8 :exec
UPDATE voice_campaigns SET person_id=$2,updated_at=now() WHERE person_id=$1;

-- source: inline:mergePersonRows
-- name: PersonMergeMergePersonRows9 :exec
INSERT INTO speaker_match_rejections(video_id,source_fingerprint,turn_hash,speaker,person_id,actor_id,rejected_at) SELECT speaker_match_rejections.video_id,speaker_match_rejections.source_fingerprint,speaker_match_rejections.turn_hash,speaker_match_rejections.speaker,$2,speaker_match_rejections.actor_id,speaker_match_rejections.rejected_at FROM speaker_match_rejections WHERE speaker_match_rejections.person_id=$1 ON CONFLICT DO NOTHING;

-- source: inline:mergePersonRows
-- name: PersonMergeMergePersonRows10 :exec
DELETE FROM speaker_match_rejections WHERE person_id=$1;

-- source: inline:mergePersonRows
-- name: PersonMergeMergePersonRows11 :exec
INSERT INTO speaker_match_proposals(video_id,source_fingerprint,turn_hash,speaker,person_id,person_name,score,runner_up_person_id,runner_up_name,runner_up_score,margin,speech_seconds,snippets,model_fingerprint,updated_at)
SELECT speaker_match_proposals.video_id,speaker_match_proposals.source_fingerprint,speaker_match_proposals.turn_hash,speaker_match_proposals.speaker,$2,(SELECT people.name FROM people WHERE people.id=$2),speaker_match_proposals.score,CASE WHEN speaker_match_proposals.runner_up_person_id=$1 OR speaker_match_proposals.runner_up_person_id=$2 THEN NULL ELSE speaker_match_proposals.runner_up_person_id END,CASE WHEN speaker_match_proposals.runner_up_person_id=$1 OR speaker_match_proposals.runner_up_person_id=$2 THEN '' ELSE speaker_match_proposals.runner_up_name END,CASE WHEN speaker_match_proposals.runner_up_person_id=$1 OR speaker_match_proposals.runner_up_person_id=$2 THEN NULL ELSE speaker_match_proposals.runner_up_score END,CASE WHEN speaker_match_proposals.runner_up_person_id=$1 OR speaker_match_proposals.runner_up_person_id=$2 THEN 0 ELSE speaker_match_proposals.margin END,speaker_match_proposals.speech_seconds,speaker_match_proposals.snippets,speaker_match_proposals.model_fingerprint,speaker_match_proposals.updated_at FROM speaker_match_proposals WHERE speaker_match_proposals.person_id=$1
ON CONFLICT(video_id,source_fingerprint,turn_hash,speaker,person_id) DO UPDATE SET person_name=EXCLUDED.person_name,score=EXCLUDED.score,runner_up_person_id=EXCLUDED.runner_up_person_id,runner_up_name=EXCLUDED.runner_up_name,runner_up_score=EXCLUDED.runner_up_score,margin=EXCLUDED.margin,speech_seconds=EXCLUDED.speech_seconds,snippets=EXCLUDED.snippets,model_fingerprint=EXCLUDED.model_fingerprint,updated_at=EXCLUDED.updated_at
WHERE EXCLUDED.score>speaker_match_proposals.score OR (EXCLUDED.score=speaker_match_proposals.score AND EXCLUDED.updated_at>speaker_match_proposals.updated_at);

-- source: inline:mergePersonRows
-- name: PersonMergeMergePersonRows12 :exec
DELETE FROM speaker_match_proposals WHERE person_id=$1;

-- source: inline:mergePersonRows
-- name: PersonMergeMergePersonRows13 :exec
UPDATE speaker_match_proposals SET runner_up_person_id=NULL,runner_up_name='',runner_up_score=NULL,margin=0 WHERE person_id=$2 AND runner_up_person_id IN ($1,$2);

-- source: inline:mergePersonRows
-- name: PersonMergeMergePersonRows14 :exec
UPDATE speaker_match_proposals SET runner_up_person_id=$2,runner_up_name=(SELECT name FROM people WHERE id=$2) WHERE person_id<>$2 AND runner_up_person_id=$1;

-- source: inline:mergePersonRows
-- name: PersonMergeMergePersonRows15 :many
WITH pages AS (
 SELECT wiki_pages.tenant_id,wiki_pages.tree,wiki_pages.slug,wiki_pages.status FROM wiki_pages WHERE wiki_pages.person_id=$1 AND wiki_pages.tree='creator' AND wiki_pages.status<>'archived' FOR UPDATE
)
UPDATE wiki_pages w SET status='archived',hidden=false,updated_at=now(),revision=revision+1,updated_by='system:person-merge'
FROM pages p WHERE w.tenant_id=p.tenant_id AND w.tree=p.tree AND w.slug=p.slug
RETURNING w.tenant_id,w.tree,w.slug,w.revision,w.title,w.body,p.status;

-- source: inline:mergePersonRows
-- name: PersonMergeMergePersonRows16 :exec
INSERT INTO wiki_revisions(tenant_id,tree,slug,revision,title,body,summary,actor_kind,actor_id) VALUES($1,$2,$3,$4,$5,$6,$7,'system','system:person-merge');

-- source: inline:mergePersonRows
-- name: PersonMergeMergePersonRows17 :exec
UPDATE people SET merged_into=$2,revision=revision+1 WHERE id=$1;
