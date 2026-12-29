-- name: ListProcessingDeadzonesForVideos :many
SELECT video_id, start_seconds, end_seconds
FROM video_processing_deadzones
WHERE video_id = ANY(sqlc.arg(video_ids)::uuid[])
ORDER BY video_id, start_seconds, end_seconds;

-- name: ListProcessingDeadzones :many
SELECT id, video_id, start_seconds, end_seconds, created_at
FROM video_processing_deadzones
WHERE video_id = sqlc.arg(video_id)
ORDER BY start_seconds, end_seconds;

-- name: InsertProcessingDeadzone :one
INSERT INTO video_processing_deadzones (video_id, start_seconds, end_seconds)
VALUES (sqlc.arg(video_id), sqlc.arg(start_seconds), sqlc.arg(end_seconds))
RETURNING id, video_id, start_seconds, end_seconds, created_at;

-- name: UpdateProcessingDeadzone :exec
UPDATE video_processing_deadzones
SET start_seconds = sqlc.arg(start_seconds), end_seconds = sqlc.arg(end_seconds)
WHERE id = sqlc.arg(id) AND video_id = sqlc.arg(video_id);

-- name: DeleteProcessingDeadzone :execrows
DELETE FROM video_processing_deadzones
WHERE id = sqlc.arg(id) AND video_id = sqlc.arg(video_id);

-- name: DeleteProcessingDeadzonesByIDs :exec
DELETE FROM video_processing_deadzones
WHERE video_id = sqlc.arg(video_id) AND id = ANY(sqlc.arg(ids)::uuid[]);

-- name: RetargetFaceRepresentativesInRange :exec
UPDATE people AS p
SET representative_id = (
    SELECT o2.id
    FROM face_observations o2
    WHERE o2.person_id = p.id
      AND o2.eligible
      AND NOT o2.dismissed
      AND NOT EXISTS (
          SELECT 1
          FROM face_index_sets s2
          WHERE s2.id = o2.set_id
            AND s2.video_id = sqlc.arg(video_id)
            AND o2.sample_ts >= sqlc.arg(start_seconds)
            AND o2.sample_ts < sqlc.arg(end_seconds)
      )
    ORDER BY o2.sample_ts, o2.id
    LIMIT 1
)
WHERE p.representative_id IN (
    SELECT o.id
    FROM face_observations o
    JOIN face_index_sets s ON s.id = o.set_id
    WHERE s.video_id = sqlc.arg(video_id)
      AND o.sample_ts >= sqlc.arg(start_seconds)
      AND o.sample_ts < sqlc.arg(end_seconds)
);

-- name: DeleteFaceObservationsInRange :execrows
DELETE FROM face_observations AS o
USING face_index_sets AS s
WHERE o.set_id = s.id
  AND s.video_id = sqlc.arg(video_id)
  AND o.sample_ts >= sqlc.arg(start_seconds)
  AND o.sample_ts < sqlc.arg(end_seconds);

-- name: DeleteFaceCorrectionsInRange :execrows
DELETE FROM face_corrections
WHERE video_id = sqlc.arg(video_id)
  AND sample_ts >= sqlc.arg(start_seconds)
  AND sample_ts < sqlc.arg(end_seconds);

-- name: DeleteVisualEmbeddingsInRange :execrows
DELETE FROM visual_frame_embeddings AS e
USING visual_index_sets AS s
WHERE e.set_id = s.id
  AND s.video_id = sqlc.arg(video_id)
  AND e.sample_ts >= sqlc.arg(start_seconds)
  AND e.sample_ts < sqlc.arg(end_seconds);

-- name: DeleteMediaEventsOverlapping :execrows
DELETE FROM media_events AS e
USING audio_event_sets AS s
WHERE e.set_id = s.id
  AND s.video_id = sqlc.arg(video_id)
  AND e.start_ts < sqlc.arg(end_seconds)
  AND e.end_ts > sqlc.arg(start_seconds);

-- name: DeleteSpeechScoresOverlapping :execrows
DELETE FROM speech_scores
WHERE video_id = sqlc.arg(video_id)
  AND start_ts < sqlc.arg(end_seconds)
  AND end_ts > sqlc.arg(start_seconds);

-- name: ListTranscriptsForTrim :many
SELECT video_id, lang, text, cues, coverage
FROM video_transcripts
WHERE video_id = sqlc.arg(video_id);

-- name: SetTranscriptCuesAndCoverage :execrows
UPDATE video_transcripts
SET text = sqlc.arg(text),
    search = to_tsvector('simple', sqlc.arg(text)),
    cues = sqlc.arg(cues),
    coverage = sqlc.arg(coverage),
    raw = '',
    updated_at = now()
WHERE video_id = sqlc.arg(video_id) AND lang = sqlc.arg(lang);

-- name: SetTranscriptCoverage :exec
UPDATE video_transcripts
SET coverage = sqlc.arg(coverage), updated_at = now()
WHERE video_id = sqlc.arg(video_id) AND lang = sqlc.arg(lang);

-- name: ListContextWindowSpans :many
SELECT id, parent_id, kind, start_ts, end_ts
FROM context_windows
WHERE video_id = sqlc.arg(video_id);

-- name: SetContextWindowSpan :exec
UPDATE context_windows
SET start_ts = sqlc.arg(start_ts),
    end_ts = sqlc.arg(end_ts),
    override_bounds = true,
    updated_at = now()
WHERE id = sqlc.arg(id);

-- name: DeleteVoiceReferencesInRange :exec
DELETE FROM voice_profile_references
WHERE video_id = sqlc.arg(video_id)
  AND sample_start_seconds < sqlc.arg(end_seconds)
  AND COALESCE(sample_end_seconds, sample_start_seconds + 0.001) > sqlc.arg(start_seconds);

-- name: RetargetSpeakerIdentityHash :exec
UPDATE video_speaker_identities
SET turn_hash = sqlc.arg(new_hash), updated_at = now()
WHERE video_id = sqlc.arg(video_id)
  AND source_fingerprint = sqlc.arg(source_fingerprint)
  AND turn_hash = sqlc.arg(old_hash)
  AND speaker = ANY(sqlc.arg(speakers)::text[]);

-- name: DeleteSpeakerIdentityHash :exec
DELETE FROM video_speaker_identities
WHERE video_id = sqlc.arg(video_id)
  AND source_fingerprint = sqlc.arg(source_fingerprint)
  AND turn_hash = sqlc.arg(old_hash);

-- name: RetargetHiddenSpeakerHash :exec
UPDATE video_hidden_speakers
SET turn_hash = sqlc.arg(new_hash)
WHERE video_id = sqlc.arg(video_id)
  AND source_fingerprint = sqlc.arg(source_fingerprint)
  AND turn_hash = sqlc.arg(old_hash)
  AND speaker = ANY(sqlc.arg(speakers)::text[]);

-- name: DeleteHiddenSpeakerHash :exec
DELETE FROM video_hidden_speakers
WHERE video_id = sqlc.arg(video_id)
  AND source_fingerprint = sqlc.arg(source_fingerprint)
  AND turn_hash = sqlc.arg(old_hash);

-- name: RetargetVoiceAutoMatchHash :exec
UPDATE voice_auto_matches
SET turn_hash = sqlc.arg(new_hash), updated_at = now()
WHERE video_id = sqlc.arg(video_id)
  AND source_fingerprint = sqlc.arg(source_fingerprint)
  AND turn_hash = sqlc.arg(old_hash)
  AND speaker = ANY(sqlc.arg(speakers)::text[]);

-- name: DeleteVoiceAutoMatchHash :exec
DELETE FROM voice_auto_matches
WHERE video_id = sqlc.arg(video_id)
  AND source_fingerprint = sqlc.arg(source_fingerprint)
  AND turn_hash = sqlc.arg(old_hash);

-- name: RetargetSpeakerRejectionHash :exec
UPDATE speaker_match_rejections
SET turn_hash = sqlc.arg(new_hash)
WHERE video_id = sqlc.arg(video_id)
  AND source_fingerprint = sqlc.arg(source_fingerprint)
  AND turn_hash = sqlc.arg(old_hash)
  AND speaker = ANY(sqlc.arg(speakers)::text[]);

-- name: DeleteSpeakerRejectionHash :exec
DELETE FROM speaker_match_rejections
WHERE video_id = sqlc.arg(video_id)
  AND source_fingerprint = sqlc.arg(source_fingerprint)
  AND turn_hash = sqlc.arg(old_hash);

-- name: RetargetSpeakerProposalHash :exec
UPDATE speaker_match_proposals
SET turn_hash = sqlc.arg(new_hash), updated_at = now()
WHERE video_id = sqlc.arg(video_id)
  AND source_fingerprint = sqlc.arg(source_fingerprint)
  AND turn_hash = sqlc.arg(old_hash)
  AND speaker = ANY(sqlc.arg(speakers)::text[]);

-- name: DeleteSpeakerProposalHash :exec
DELETE FROM speaker_match_proposals
WHERE video_id = sqlc.arg(video_id)
  AND source_fingerprint = sqlc.arg(source_fingerprint)
  AND turn_hash = sqlc.arg(old_hash);

-- name: RetargetVoiceReferenceHash :exec
UPDATE voice_profile_references
SET turn_hash = sqlc.arg(new_hash)
WHERE video_id = sqlc.arg(video_id)
  AND source_fingerprint = sqlc.arg(source_fingerprint)
  AND turn_hash = sqlc.arg(old_hash)
  AND speaker = ANY(sqlc.arg(speakers)::text[]);

-- name: DeleteVoiceReferenceHash :exec
DELETE FROM voice_profile_references
WHERE video_id = sqlc.arg(video_id)
  AND source_fingerprint = sqlc.arg(source_fingerprint)
  AND turn_hash = sqlc.arg(old_hash);
