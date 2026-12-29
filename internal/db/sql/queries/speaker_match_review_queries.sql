-- name: ListSpeakerMatchRejectionsForVersion :many
SELECT speaker, person_id
FROM speaker_match_rejections
WHERE video_id = sqlc.arg(video_id)
  AND source_fingerprint = sqlc.arg(source_fingerprint)
  AND turn_hash = sqlc.arg(turn_hash);

-- name: InsertSpeakerMatchRejection :exec
INSERT INTO speaker_match_rejections (
    video_id, source_fingerprint, turn_hash, speaker, person_id, actor_id
) VALUES (
    sqlc.arg(video_id), sqlc.arg(source_fingerprint), sqlc.arg(turn_hash),
    sqlc.arg(speaker), sqlc.arg(person_id), sqlc.arg(actor_id)
)
ON CONFLICT (video_id, source_fingerprint, turn_hash, speaker, person_id)
DO UPDATE SET actor_id = EXCLUDED.actor_id, rejected_at = NOW();

-- name: DeleteRejectedVoiceAutoMatch :exec
DELETE FROM voice_auto_matches m
USING voice_profiles p
WHERE m.video_id = sqlc.arg(video_id)
  AND m.source_fingerprint = sqlc.arg(source_fingerprint)
  AND m.turn_hash = sqlc.arg(turn_hash)
  AND m.speaker = sqlc.arg(speaker)
  AND p.id = m.profile_id
  AND p.person_id = sqlc.arg(person_id);

-- name: ListUnconfirmedSpeakerReviewTurns :many
SELECT v.id AS video_id, st.source_fingerprint, st.turn_hash, st.turns
FROM videos v
JOIN speaker_turns st ON st.video_id = v.id
WHERE v.tenant_id = sqlc.arg(tenant_id)
  AND st.source_fingerprint <> '' AND st.turn_hash <> ''
  AND NOT EXISTS (
      SELECT 1 FROM video_speaker_identities i
      WHERE i.video_id = v.id AND i.source_fingerprint = st.source_fingerprint
        AND i.turn_hash = st.turn_hash
  )
ORDER BY st.updated_at DESC, v.id
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: ClearSpeakerMatchProposalsForVersion :exec
DELETE FROM speaker_match_proposals
WHERE video_id = sqlc.arg(video_id)
  AND source_fingerprint = sqlc.arg(source_fingerprint)
  AND turn_hash = sqlc.arg(turn_hash);

-- name: DeleteSpeakerMatchProposal :exec
DELETE FROM speaker_match_proposals
WHERE video_id = sqlc.arg(video_id)
  AND source_fingerprint = sqlc.arg(source_fingerprint)
  AND turn_hash = sqlc.arg(turn_hash)
  AND speaker = sqlc.arg(speaker)
  AND person_id = sqlc.arg(person_id);

-- name: UpsertSpeakerMatchProposal :exec
INSERT INTO speaker_match_proposals (
    video_id, source_fingerprint, turn_hash, speaker, person_id, person_name, score,
    runner_up_person_id, runner_up_name, runner_up_score, margin, speech_seconds, snippets, model_fingerprint
) VALUES (
    sqlc.arg(video_id), sqlc.arg(source_fingerprint), sqlc.arg(turn_hash), sqlc.arg(speaker),
    sqlc.arg(person_id), sqlc.arg(person_name), sqlc.arg(score), sqlc.narg(runner_up_person_id),
    sqlc.arg(runner_up_name), sqlc.narg(runner_up_score), sqlc.arg(margin), sqlc.arg(speech_seconds),
    sqlc.arg(snippets), sqlc.arg(model_fingerprint)
)
ON CONFLICT (video_id, source_fingerprint, turn_hash, speaker, person_id) DO UPDATE SET
    person_name = EXCLUDED.person_name, score = EXCLUDED.score,
    runner_up_person_id = EXCLUDED.runner_up_person_id, runner_up_name = EXCLUDED.runner_up_name,
    runner_up_score = EXCLUDED.runner_up_score, margin = EXCLUDED.margin,
    speech_seconds = EXCLUDED.speech_seconds, snippets = EXCLUDED.snippets,
    model_fingerprint = EXCLUDED.model_fingerprint, updated_at = NOW();

-- name: ListSpeakerMatchReviews :many
WITH proposals AS (
    SELECT p.video_id, p.source_fingerprint, p.turn_hash, p.speaker, p.person_id, p.person_name,
           p.score, p.runner_up_person_id, p.runner_up_name, p.runner_up_score, p.margin,
           p.speech_seconds, p.snippets, p.updated_at
    FROM speaker_match_proposals p
    JOIN videos v ON v.id = p.video_id
    JOIN people person ON person.id = p.person_id AND person.hidden = false AND person.merged_into IS NULL
    JOIN speaker_turns st ON st.video_id = p.video_id
        AND st.source_fingerprint = p.source_fingerprint AND st.turn_hash = p.turn_hash
    WHERE v.tenant_id = sqlc.arg(tenant_id) AND v.deleted_at IS NULL AND p.person_id = sqlc.arg(person_id)
      AND NOT EXISTS (SELECT 1 FROM video_speaker_identities i
          WHERE i.video_id = p.video_id AND i.source_fingerprint = p.source_fingerprint
            AND i.turn_hash = p.turn_hash AND i.speaker = p.speaker)
      AND NOT EXISTS (SELECT 1 FROM speaker_match_rejections r
          WHERE r.video_id = p.video_id AND r.source_fingerprint = p.source_fingerprint
            AND r.turn_hash = p.turn_hash AND r.speaker = p.speaker AND r.person_id = p.person_id)
), legacy_matches AS (
    SELECT m.video_id, m.source_fingerprint, m.turn_hash, m.speaker, p.person_id, pe.name AS person_name,
           m.score, NULL::uuid AS runner_up_person_id, ''::text AS runner_up_name,
           NULL::double precision AS runner_up_score, m.margin,
           COALESCE((SELECT SUM(GREATEST(0, (turn->>'end')::double precision - (turn->>'start')::double precision))
                     FROM jsonb_array_elements(st.turns) turn WHERE turn->>'speaker' = m.speaker), 0) AS speech_seconds,
           COALESCE((
               SELECT jsonb_agg(jsonb_build_object('start', x.start_at, 'end', LEAST(x.end_at, x.start_at + 8)) ORDER BY x.start_at)
               FROM (
                   SELECT (turn->>'start')::double precision AS start_at,
                          (turn->>'end')::double precision AS end_at
                   FROM jsonb_array_elements(st.turns) turn
                   WHERE turn->>'speaker' = m.speaker
                     AND (turn->>'start')::double precision >= 0
                     AND (turn->>'end')::double precision > (turn->>'start')::double precision
                   ORDER BY (turn->>'start')::double precision
                   LIMIT 3
               ) x
           ), '[]'::jsonb) AS snippets, m.updated_at
    FROM voice_auto_matches m
    JOIN videos v ON v.id = m.video_id
    JOIN speaker_turns st ON st.video_id = m.video_id
        AND st.source_fingerprint = m.source_fingerprint AND st.turn_hash = m.turn_hash
    JOIN voice_profiles p ON p.id = m.profile_id
    JOIN people pe ON pe.id = p.person_id
    JOIN people person ON person.id = p.person_id AND person.hidden = false AND person.merged_into IS NULL
    WHERE v.tenant_id = sqlc.arg(tenant_id) AND v.deleted_at IS NULL AND p.person_id = sqlc.arg(person_id)
      AND NOT EXISTS (SELECT 1 FROM speaker_match_proposals proposal
          WHERE proposal.video_id = m.video_id AND proposal.source_fingerprint = m.source_fingerprint
            AND proposal.turn_hash = m.turn_hash AND proposal.speaker = m.speaker AND proposal.person_id = p.person_id)
      AND NOT EXISTS (SELECT 1 FROM video_speaker_identities i
          WHERE i.video_id = m.video_id AND i.source_fingerprint = m.source_fingerprint
            AND i.turn_hash = m.turn_hash AND i.speaker = m.speaker)
      AND NOT EXISTS (SELECT 1 FROM speaker_match_rejections r
          WHERE r.video_id = m.video_id AND r.source_fingerprint = m.source_fingerprint
            AND r.turn_hash = m.turn_hash AND r.speaker = m.speaker AND r.person_id = p.person_id)
)
SELECT video_id, source_fingerprint, turn_hash, speaker, person_id, person_name, score,
       runner_up_person_id, runner_up_name, runner_up_score, margin, speech_seconds, snippets, updated_at
FROM (SELECT * FROM proposals UNION ALL SELECT * FROM legacy_matches) reviews
ORDER BY updated_at DESC, video_id, speaker
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: LockSpeakerMatchReviewVersion :one
SELECT st.source_fingerprint, st.turn_hash, st.turns,
       COALESCE(v.tenant_id, '00000000-0000-0000-0000-000000000000'::uuid) AS tenant_id
FROM speaker_turns st JOIN videos v ON v.id = st.video_id
WHERE st.video_id = sqlc.arg(video_id) AND v.deleted_at IS NULL
FOR UPDATE OF st, v;

-- name: CheckSpeakerMatchProfileScope :one
SELECT EXISTS (SELECT 1 FROM voice_profiles vp JOIN people pe ON pe.id = vp.person_id
  WHERE vp.tenant_id = sqlc.arg(tenant_id) AND vp.person_id = sqlc.arg(person_id)
    AND pe.hidden = false AND pe.merged_into IS NULL);

-- name: CheckVideoSpeakerMatchScope :one
SELECT EXISTS (SELECT 1 FROM videos WHERE id = sqlc.arg(video_id)
  AND COALESCE(tenant_id, '00000000-0000-0000-0000-000000000000'::uuid) = sqlc.arg(tenant_id));

-- name: GetVoiceMatchPersonReviewInfo :one
SELECT pe.id, pe.name
FROM voice_profiles p JOIN people pe ON pe.id = p.person_id
WHERE p.id = sqlc.arg(profile_id) AND p.tenant_id = sqlc.arg(tenant_id);

-- name: CountSpeakerMatchReviews :one
WITH proposal_count AS (
    SELECT count(*)::bigint AS n
    FROM speaker_match_proposals p JOIN videos v ON v.id = p.video_id
    JOIN speaker_turns st ON st.video_id = p.video_id AND st.source_fingerprint = p.source_fingerprint AND st.turn_hash = p.turn_hash
WHERE v.tenant_id = sqlc.arg(tenant_id) AND v.deleted_at IS NULL AND p.person_id = sqlc.arg(person_id)
      AND NOT EXISTS (SELECT 1 FROM video_speaker_identities i WHERE i.video_id = p.video_id AND i.source_fingerprint = p.source_fingerprint AND i.turn_hash = p.turn_hash AND i.speaker = p.speaker)
      AND NOT EXISTS (SELECT 1 FROM speaker_match_rejections r WHERE r.video_id = p.video_id AND r.source_fingerprint = p.source_fingerprint AND r.turn_hash = p.turn_hash AND r.speaker = p.speaker AND r.person_id = p.person_id)
), legacy_count AS (
    SELECT count(*)::bigint AS n
    FROM voice_auto_matches m JOIN videos v ON v.id = m.video_id JOIN voice_profiles p ON p.id = m.profile_id
    JOIN speaker_turns st ON st.video_id = m.video_id AND st.source_fingerprint = m.source_fingerprint AND st.turn_hash = m.turn_hash
WHERE v.tenant_id = sqlc.arg(tenant_id) AND v.deleted_at IS NULL AND p.person_id = sqlc.arg(person_id)
      AND NOT EXISTS (SELECT 1 FROM speaker_match_proposals x WHERE x.video_id = m.video_id AND x.source_fingerprint = m.source_fingerprint AND x.turn_hash = m.turn_hash AND x.speaker = m.speaker AND x.person_id = p.person_id)
      AND NOT EXISTS (SELECT 1 FROM video_speaker_identities i WHERE i.video_id = m.video_id AND i.source_fingerprint = m.source_fingerprint AND i.turn_hash = m.turn_hash AND i.speaker = m.speaker)
      AND NOT EXISTS (SELECT 1 FROM speaker_match_rejections r WHERE r.video_id = m.video_id AND r.source_fingerprint = m.source_fingerprint AND r.turn_hash = m.turn_hash AND r.speaker = m.speaker AND r.person_id = p.person_id)
)
SELECT (SELECT n FROM proposal_count) + (SELECT n FROM legacy_count) AS count;
