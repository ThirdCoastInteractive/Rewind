-- name: LockVoiceEnrollmentContext :one
SELECT st.source_fingerprint, st.turn_hash, st.turns,
       COALESCE(v.tenant_id, '00000000-0000-0000-0000-000000000000'::uuid) AS tenant_id,
       i.person_id
FROM speaker_turns st
JOIN videos v ON v.id = st.video_id
JOIN video_speaker_identities i ON i.video_id = st.video_id
    AND i.source_fingerprint = st.source_fingerprint
    AND i.turn_hash = st.turn_hash
WHERE st.video_id = sqlc.arg(video_id)
  AND i.speaker = sqlc.arg(speaker)
  AND st.source_fingerprint = sqlc.arg(source_fingerprint)
  AND st.turn_hash = sqlc.arg(turn_hash)
  AND i.person_id IS NOT NULL
FOR UPDATE OF st;

-- name: GetVoiceMatchTurns :one
SELECT source_fingerprint, turn_hash, turns
FROM speaker_turns
WHERE video_id = sqlc.arg(video_id);

-- name: RefreshVoiceReferences :execrows
-- One enrollment-only job per current recording and recipe. Existing matches
-- must remain intact while the new gallery is being assembled.
WITH capacity AS (
    SELECT GREATEST(0, 4 - count(*)) AS available FROM ml_jobs
    WHERE kind = 'voice_match' AND status IN ('queued','processing','retry_wait')
), seeds AS (
    SELECT v.id, st.source_fingerprint || ':' || st.turn_hash AS input_hash
    FROM videos v JOIN speaker_turns st ON st.video_id = v.id
    WHERE v.media = 'file' AND v.deleted_at IS NULL AND NOT v.ingest_open
      AND NULLIF(btrim(v.video_path),'') IS NOT NULL
      AND NOT COALESCE(v.automation_hold->'kinds' ?| ARRAY['all','voice_match'],false)
      AND NOT EXISTS (SELECT 1 FROM runtime_settings WHERE key = 'ml.paused' AND value = 'true'::jsonb)
      AND EXISTS (
        SELECT 1 FROM voice_profile_references r
        JOIN voice_profiles p ON p.id = r.profile_id
        JOIN video_speaker_identities i ON i.video_id = r.video_id
          AND i.source_fingerprint = r.source_fingerprint AND i.turn_hash = r.turn_hash
          AND i.speaker = r.speaker AND i.person_id = p.person_id
        WHERE r.video_id = v.id AND r.source_fingerprint = st.source_fingerprint AND r.turn_hash = st.turn_hash
          AND p.enabled AND p.eligibility IN ('public_figure','consented')
          AND p.tenant_id = COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)
          AND EXISTS (SELECT 1 FROM voice_reference_embeddings e WHERE e.reference_id = r.id)
      )
      AND NOT EXISTS (
        SELECT 1 FROM ml_jobs j WHERE j.video_id = v.id AND j.kind = 'voice_match'
          AND j.input_hash = st.source_fingerprint || ':' || st.turn_hash
          AND (j.prompt_version = sqlc.arg(prompt_version)::text OR j.status IN
              ('queued','processing','retry_wait','waiting_assets','waiting_model','paused','cancelled'))
      )
    ORDER BY v.id LIMIT (SELECT available FROM capacity)
    FOR NO KEY UPDATE OF v SKIP LOCKED
)
INSERT INTO ml_jobs(video_id,kind,status,priority,model_digest,prompt_version,input_hash)
SELECT id,'voice_match','queued',sqlc.arg(priority)::int,sqlc.arg(model_digest)::text,
       sqlc.arg(prompt_version)::text,input_hash FROM seeds
ON CONFLICT DO NOTHING;

-- name: ReconcileVoiceSampling :execrows
WITH sweep AS MATERIALIZED (
    SELECT pg_try_advisory_xact_lock(hashtextextended('rewind-voice-sampling', 0)) AS acquired
), eligible_seeds AS MATERIALIZED (
    SELECT p.tenant_id, r.video_id,
           EXISTS (
               SELECT 1 FROM voice_reference_embeddings e
               WHERE e.reference_id = r.id AND e.sample_count >= 3 AND e.speech_seconds >= 12
           ) AS embedded
    FROM voice_profiles p
    JOIN voice_profile_references r ON r.profile_id = p.id
    JOIN videos seed ON seed.id = r.video_id AND seed.deleted_at IS NULL
    JOIN speaker_turns st ON st.video_id = r.video_id
        AND st.source_fingerprint = r.source_fingerprint AND st.turn_hash = r.turn_hash
    JOIN video_speaker_identities i ON i.video_id = r.video_id
        AND i.source_fingerprint = r.source_fingerprint AND i.turn_hash = r.turn_hash
        AND i.speaker = r.speaker AND i.person_id = p.person_id
    WHERE p.enabled AND p.eligibility IN ('public_figure','consented')
      AND COALESCE(seed.tenant_id, '00000000-0000-0000-0000-000000000000'::uuid) = p.tenant_id
), capacity AS (
    SELECT GREATEST(0, sqlc.arg(queue_limit)::int - count(*)) AS available
    FROM ml_jobs
    WHERE kind = 'voice_match' AND voice_campaign_target_id IS NULL
      AND status IN ('queued','processing','retry_wait','waiting_assets','waiting_model')
), candidates AS (
    SELECT j.video_id, j.input_hash
    FROM ml_jobs j
    JOIN videos v ON v.id = j.video_id
    JOIN speaker_turns st ON st.video_id = j.video_id
        AND j.input_hash = st.source_fingerprint || ':' || st.turn_hash
    WHERE (SELECT acquired FROM sweep) AND j.kind = 'voice_match'
      AND j.voice_campaign_target_id IS NULL AND j.prompt_version = 'voice-match-v1'
      AND ((j.status = 'succeeded' AND j.checkpoint @> '{"voice_match":{"decisions":[{"reason":"no_usable_target_embedding"}]}}')
           OR (j.status = 'failed' AND (j.last_error LIKE '%turns must be a bounded list%'
                                    OR j.last_error LIKE '%speaker is outside speaker_0..speaker_7%'
                                    OR j.last_error LIKE '%request too large%')))
      AND v.media = 'file' AND v.deleted_at IS NULL AND NOT v.ingest_open
      AND NULLIF(btrim(v.video_path), '') IS NOT NULL
      AND NOT COALESCE(v.automation_hold->'kinds' ?| ARRAY['all','voice_match'], false)
      AND NOT EXISTS (SELECT 1 FROM runtime_settings WHERE key = 'ml.paused' AND value = 'true'::jsonb)
      AND EXISTS (
          SELECT 1 FROM eligible_seeds seed
          WHERE seed.tenant_id = COALESCE(v.tenant_id, '00000000-0000-0000-0000-000000000000'::uuid)
            AND (seed.embedded OR seed.video_id = v.id)
      )
      AND NOT EXISTS (
          SELECT 1 FROM ml_jobs peer
          WHERE peer.video_id = j.video_id AND peer.kind = 'voice_match'
            AND peer.voice_campaign_target_id IS NULL AND peer.input_hash = j.input_hash AND peer.id <> j.id
            AND (peer.prompt_version = sqlc.arg(prompt_version)::text
                 OR peer.status IN ('queued','processing','retry_wait','waiting_assets','waiting_model','paused')
                 OR (peer.updated_at, peer.created_at, peer.id) > (j.updated_at, j.created_at, j.id))
      )
    ORDER BY (j.status = 'failed') DESC, j.updated_at DESC, j.id
    LIMIT (SELECT available FROM capacity)
    FOR NO KEY UPDATE OF v SKIP LOCKED
)
INSERT INTO ml_jobs(video_id, kind, status, priority, model_digest, prompt_version, input_hash)
SELECT video_id, 'voice_match', 'queued', sqlc.arg(priority)::int, sqlc.arg(model_digest)::text,
       sqlc.arg(prompt_version)::text, input_hash
FROM candidates
ON CONFLICT DO NOTHING;

-- name: UpsertVoiceProfile :one
INSERT INTO voice_profiles (tenant_id, person_id, eligibility, actor_id)
VALUES (sqlc.arg(tenant_id), sqlc.arg(person_id), sqlc.arg(eligibility), sqlc.arg(actor_id))
ON CONFLICT (tenant_id, person_id) WHERE person_id IS NOT NULL DO UPDATE SET
    eligibility = EXCLUDED.eligibility,
    actor_id = EXCLUDED.actor_id,
    updated_at = NOW()
RETURNING id, tenant_id, person_id, eligibility, enabled;

-- name: UpsertVoiceProfileReference :one
INSERT INTO voice_profile_references (
    profile_id, video_id, source_fingerprint, turn_hash, speaker, actor_id,
    sample_start_seconds, sample_end_seconds, sample_spans
) VALUES (
    sqlc.arg(profile_id), sqlc.arg(video_id), sqlc.arg(source_fingerprint),
    sqlc.arg(turn_hash), sqlc.arg(speaker), sqlc.arg(actor_id),
    sqlc.arg(sample_start_seconds), sqlc.narg(sample_end_seconds),
    COALESCE(sqlc.narg(sample_spans)::jsonb, '[]'::jsonb)
)
ON CONFLICT (profile_id, video_id, source_fingerprint, turn_hash, speaker, sample_start_seconds, sample_end_seconds) DO UPDATE SET
    actor_id = EXCLUDED.actor_id, sample_spans = EXCLUDED.sample_spans
RETURNING id;

-- name: SetVoiceProfileEnabled :execrows
WITH current_mapping AS (
    SELECT COALESCE(v.tenant_id, '00000000-0000-0000-0000-000000000000'::uuid) AS tenant_id,
           i.person_id
    FROM speaker_turns st
    JOIN videos v ON v.id = st.video_id
    JOIN video_speaker_identities i ON i.video_id = st.video_id
        AND i.source_fingerprint = st.source_fingerprint
        AND i.turn_hash = st.turn_hash
    WHERE st.video_id = sqlc.arg(video_id)
      AND i.person_id = sqlc.arg(person_id)
      AND i.speaker = sqlc.arg(speaker)
)
UPDATE voice_profiles p
SET enabled = sqlc.arg(enabled), actor_id = sqlc.arg(actor_id), updated_at = NOW()
FROM current_mapping m
WHERE p.tenant_id = m.tenant_id AND p.person_id = m.person_id;

-- name: GetCurrentVoiceProfileInfo :one
SELECT p.person_id, pe.name AS person_name, p.eligibility, p.enabled,
       COALESCE(stats.reference_count, 0)::bigint AS reference_count,
       COALESCE(stats.pending_references, 0)::bigint AS pending_references,
       COALESCE(stats.speech_seconds, 0)::double precision AS speech_seconds
FROM speaker_turns st
JOIN videos v ON v.id = st.video_id
JOIN video_speaker_identities i ON i.video_id = st.video_id
    AND i.source_fingerprint = st.source_fingerprint
    AND i.turn_hash = st.turn_hash
    AND i.speaker = sqlc.arg(speaker)
JOIN voice_profiles p ON p.tenant_id = COALESCE(v.tenant_id, '00000000-0000-0000-0000-000000000000'::uuid)
    AND p.person_id = i.person_id
JOIN people pe ON pe.id = p.person_id
LEFT JOIN LATERAL (
    SELECT COUNT(DISTINCT r.id) FILTER (WHERE e.embedding_count > 0) AS reference_count,
           COUNT(DISTINCT r.id) FILTER (WHERE e.embedding_count = 0) AS pending_references,
           COALESCE(SUM(e.speech_seconds), 0) AS speech_seconds
    FROM voice_profile_references r
    JOIN videos seed ON seed.id = r.video_id
    JOIN speaker_turns seed_turns ON seed_turns.video_id = r.video_id
        AND seed_turns.source_fingerprint = r.source_fingerprint AND seed_turns.turn_hash = r.turn_hash
    JOIN video_speaker_identities seed_identity ON seed_identity.video_id = r.video_id
        AND seed_identity.source_fingerprint = r.source_fingerprint
        AND seed_identity.turn_hash = r.turn_hash AND seed_identity.speaker = r.speaker
        AND seed_identity.person_id = p.person_id
    LEFT JOIN LATERAL (
        SELECT COUNT(*) AS embedding_count, COALESCE(SUM(re.speech_seconds), 0) AS speech_seconds
        FROM voice_reference_embeddings re
        WHERE re.reference_id = r.id
    ) e ON TRUE
    WHERE r.profile_id = p.id
      AND COALESCE(seed.tenant_id, '00000000-0000-0000-0000-000000000000'::uuid) = p.tenant_id
) stats ON TRUE
WHERE st.video_id = sqlc.arg(video_id);

-- name: HasEligibleVoiceProfiles :one
SELECT EXISTS (
    SELECT 1
    FROM videos v
    JOIN voice_profiles p ON p.tenant_id = COALESCE(v.tenant_id, '00000000-0000-0000-0000-000000000000'::uuid)
    JOIN voice_profile_references r ON r.profile_id = p.id
    JOIN videos seed ON seed.id = r.video_id
    JOIN speaker_turns seed_turns ON seed_turns.video_id = r.video_id
        AND seed_turns.source_fingerprint = r.source_fingerprint
        AND seed_turns.turn_hash = r.turn_hash
    JOIN video_speaker_identities i ON i.video_id = r.video_id
        AND i.source_fingerprint = r.source_fingerprint
        AND i.turn_hash = r.turn_hash AND i.speaker = r.speaker
        AND i.person_id = p.person_id
    WHERE v.id = sqlc.arg(video_id)
      AND COALESCE(seed.tenant_id, '00000000-0000-0000-0000-000000000000'::uuid) = p.tenant_id
      AND p.enabled AND p.eligibility IN ('public_figure', 'consented')
      AND (
          (r.video_id = v.id AND EXISTS (
              SELECT 1 FROM speaker_turns own_turns WHERE own_turns.video_id = v.id
                AND own_turns.source_fingerprint = r.source_fingerprint AND own_turns.turn_hash = r.turn_hash
          ))
          OR EXISTS (
              SELECT 1 FROM voice_reference_embeddings usable
              WHERE usable.reference_id = r.id
              GROUP BY usable.reference_id
              HAVING SUM(usable.sample_count) >= 3 AND SUM(usable.speech_seconds) >= 12
          )
      )
);

-- name: ListVoiceReferenceEmbeddings :many
SELECT p.id AS profile_id, r.id AS reference_id, p.person_id,
       COALESCE(NULLIF(seed.file_hash,''), r.source_fingerprint)::text AS recording_key,
       (r.sample_end_seconds IS NOT NULL)::boolean AS curated,
       e.model_fingerprint, e.vector_json, e.sample_count, e.speech_seconds
FROM videos target
JOIN voice_profiles p ON p.tenant_id = COALESCE(target.tenant_id, '00000000-0000-0000-0000-000000000000'::uuid)
JOIN voice_profile_references r ON r.profile_id = p.id
JOIN videos seed ON seed.id = r.video_id
JOIN speaker_turns seed_turns ON seed_turns.video_id = r.video_id
    AND seed_turns.source_fingerprint = r.source_fingerprint
    AND seed_turns.turn_hash = r.turn_hash
JOIN video_speaker_identities i ON i.video_id = r.video_id
    AND i.source_fingerprint = r.source_fingerprint
    AND i.turn_hash = r.turn_hash AND i.speaker = r.speaker
    AND i.person_id = p.person_id
JOIN voice_reference_embeddings e ON e.reference_id = r.id
WHERE target.id = sqlc.arg(video_id)
  AND seed.id <> target.id AND seed.deleted_at IS NULL
  AND (NULLIF(target.file_hash,'') IS NULL OR seed.file_hash IS DISTINCT FROM target.file_hash)
  AND COALESCE(seed.tenant_id, '00000000-0000-0000-0000-000000000000'::uuid) = p.tenant_id
  AND p.enabled AND p.eligibility IN ('public_figure', 'consented')
  AND e.model_fingerprint = sqlc.arg(model_fingerprint)
ORDER BY p.id, r.video_id, r.speaker, e.embedding_index;

-- name: ListVoiceEnrollmentTargets :many
SELECT r.id AS reference_id, r.profile_id, r.speaker, r.sample_start_seconds, r.sample_end_seconds, r.sample_spans
FROM voice_profile_references r
JOIN voice_profiles p ON p.id = r.profile_id
JOIN videos seed ON seed.id = r.video_id
JOIN speaker_turns st ON st.video_id = r.video_id
    AND st.source_fingerprint = r.source_fingerprint AND st.turn_hash = r.turn_hash
JOIN video_speaker_identities i ON i.video_id = r.video_id
    AND i.source_fingerprint = r.source_fingerprint AND i.turn_hash = r.turn_hash
    AND i.speaker = r.speaker AND i.person_id = p.person_id
WHERE r.video_id = sqlc.arg(video_id)
  AND r.source_fingerprint = sqlc.arg(source_fingerprint)
  AND r.turn_hash = sqlc.arg(turn_hash)
  AND COALESCE(seed.tenant_id, '00000000-0000-0000-0000-000000000000'::uuid) = p.tenant_id
  AND p.enabled AND p.eligibility IN ('public_figure', 'consented');

-- name: ReplaceVoiceReferenceEmbeddings :exec
DELETE FROM voice_reference_embeddings
WHERE reference_id = sqlc.arg(reference_id)
  AND model_fingerprint = sqlc.arg(model_fingerprint);

-- name: InsertVoiceReferenceEmbedding :exec
INSERT INTO voice_reference_embeddings (
    reference_id, model_fingerprint, embedding_index, vector_json, sample_count, speech_seconds
) VALUES (
    sqlc.arg(reference_id), sqlc.arg(model_fingerprint), sqlc.arg(embedding_index),
    sqlc.arg(vector_json), sqlc.arg(sample_count), sqlc.arg(speech_seconds)
);

-- name: ClearVoiceAutoMatches :exec
DELETE FROM voice_auto_matches
WHERE video_id = sqlc.arg(video_id)
  AND source_fingerprint = sqlc.arg(source_fingerprint)
  AND turn_hash = sqlc.arg(turn_hash);

-- name: UpsertVoiceAutoMatch :exec
INSERT INTO voice_auto_matches (
    video_id, source_fingerprint, turn_hash, speaker, profile_id,
    model_fingerprint, score, margin, updated_at
) VALUES (
    sqlc.arg(video_id), sqlc.arg(source_fingerprint), sqlc.arg(turn_hash),
    sqlc.arg(speaker), sqlc.arg(profile_id), sqlc.arg(model_fingerprint),
    sqlc.arg(score), sqlc.arg(margin), NOW()
)
ON CONFLICT (video_id, source_fingerprint, turn_hash, speaker) DO UPDATE SET
    profile_id = EXCLUDED.profile_id,
    model_fingerprint = EXCLUDED.model_fingerprint,
    score = EXCLUDED.score,
    margin = EXCLUDED.margin,
    updated_at = NOW();

-- name: ListValidVoiceAutoMatches :many
SELECT m.speaker, m.score, m.margin, p.person_id, pe.name AS person_name,
       COALESCE((
           SELECT NULLIF(source_identity.display_name, '')
           FROM voice_profile_references source_ref
           JOIN videos source_video ON source_video.id = source_ref.video_id
           JOIN speaker_turns source_turns ON source_turns.video_id = source_ref.video_id
               AND source_turns.source_fingerprint = source_ref.source_fingerprint
               AND source_turns.turn_hash = source_ref.turn_hash
           JOIN video_speaker_identities source_identity ON source_identity.video_id = source_ref.video_id
               AND source_identity.source_fingerprint = source_ref.source_fingerprint
               AND source_identity.turn_hash = source_ref.turn_hash
               AND source_identity.speaker = source_ref.speaker
               AND source_identity.person_id = p.person_id
           JOIN voice_reference_embeddings source_embedding ON source_embedding.reference_id = source_ref.id
               AND source_embedding.model_fingerprint = m.model_fingerprint
           WHERE source_ref.profile_id = p.id
             AND COALESCE(source_video.tenant_id, '00000000-0000-0000-0000-000000000000'::uuid) = p.tenant_id
             AND source_embedding.sample_count >= 3 AND source_embedding.speech_seconds >= 12
           ORDER BY source_ref.created_at DESC
           LIMIT 1
       ), pe.name) AS display_name
FROM voice_auto_matches m
JOIN speaker_turns target_turns ON target_turns.video_id = m.video_id
    AND target_turns.source_fingerprint = m.source_fingerprint
    AND target_turns.turn_hash = m.turn_hash
JOIN videos target ON target.id = m.video_id
JOIN voice_profiles p ON p.id = m.profile_id
    AND p.tenant_id = COALESCE(target.tenant_id, '00000000-0000-0000-0000-000000000000'::uuid)
JOIN people pe ON pe.id = p.person_id
WHERE m.video_id = sqlc.arg(video_id)
  AND m.source_fingerprint = sqlc.arg(source_fingerprint)
  AND m.turn_hash = sqlc.arg(turn_hash)
  AND p.enabled AND p.eligibility IN ('public_figure', 'consented')
  AND EXISTS (
      SELECT 1
      FROM voice_profile_references r
      JOIN videos seed ON seed.id = r.video_id
      JOIN speaker_turns seed_turns ON seed_turns.video_id = r.video_id
          AND seed_turns.source_fingerprint = r.source_fingerprint
          AND seed_turns.turn_hash = r.turn_hash
      JOIN video_speaker_identities i ON i.video_id = r.video_id
          AND i.source_fingerprint = r.source_fingerprint
          AND i.turn_hash = r.turn_hash AND i.speaker = r.speaker
          AND i.person_id = p.person_id
      JOIN voice_reference_embeddings e ON e.reference_id = r.id
          AND e.model_fingerprint = m.model_fingerprint
          AND e.sample_count >= 3 AND e.speech_seconds >= 12
      WHERE r.profile_id = p.id
        AND COALESCE(seed.tenant_id, '00000000-0000-0000-0000-000000000000'::uuid) = p.tenant_id
  )
  AND NOT EXISTS (
      SELECT 1 FROM video_speaker_identities manual
      WHERE manual.video_id = m.video_id
        AND manual.source_fingerprint = m.source_fingerprint
        AND manual.turn_hash = m.turn_hash
        AND manual.speaker = m.speaker
  )
ORDER BY m.speaker;

-- name: ListCreatorHostPersonIDs :many
SELECT h.person_id FROM person_shows h JOIN people p ON p.id=h.person_id WHERE h.show_creator_id = sqlc.arg(creator_id) AND h.role IN ('host','co-host') AND NOT p.hidden AND p.merged_into IS NULL;

-- name: ListVideoEffectiveHostPersonIDs :many
SELECT DISTINCT h.person_id
FROM effective_video_shows evs
JOIN person_shows h ON h.show_creator_id=evs.show_creator_id AND h.role IN ('host','co-host')
JOIN people p ON p.id=h.person_id
WHERE evs.video_id=sqlc.arg(video_id) AND NOT p.hidden AND p.merged_into IS NULL;

-- name: GetVideoVoiceShow :one
SELECT effective.show_creator_id,
       ch.creator_id AS publishing_creator_id,
       EXISTS (SELECT 1 FROM person_shows h WHERE h.show_creator_id = ch.creator_id AND h.role IN ('host','co-host')) AS publishing_creator_has_hosts
FROM videos v
LEFT JOIN channels ch ON ch.id = v.channel_row_id
LEFT JOIN LATERAL (
 SELECT show_creator_id FROM effective_video_shows
 WHERE video_id=v.id ORDER BY created_at NULLS LAST,show_creator_id LIMIT 1
) effective ON true
WHERE v.id = sqlc.arg(video_id);

-- ListVideoVoiceLinkedPersonIDs uses explicit personal creator and resolved wiki identities only.
-- These are review evidence, never a substitute for acoustic confidence.
-- name: ListVideoVoiceLinkedPersonIDs :many
SELECT DISTINCT p.id FROM videos v LEFT JOIN channels ch ON ch.id=v.channel_row_id
JOIN people p ON p.creator_id=ch.creator_id OR EXISTS(
 SELECT 1 FROM wiki_pages w WHERE w.person_id=p.id
 AND (w.creator_id=ch.creator_id OR EXISTS (SELECT 1 FROM effective_video_shows evs WHERE evs.video_id=v.id AND evs.show_creator_id=w.creator_id)) AND w.status<>'archived'
 AND w.tenant_id=COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)
)
WHERE v.id=sqlc.arg(video_id) AND NOT p.hidden AND p.merged_into IS NULL;
