-- CancelVideoMLJobs stops claimable work for one video.
-- A worker that is publishing blocks on the job row, then the cancel lands
-- before the stored result is removed.
-- name: CancelVideoMLJobs :execrows
UPDATE ml_jobs
SET status = 'cancelled',
    locked_at = NULL,
    locked_by = '',
    lease_token = NULL,
    last_error = CASE WHEN last_error = '' THEN 'cleared' ELSE last_error END,
    updated_at = now()
WHERE video_id = sqlc.arg(video_id)
  AND kind = ANY(sqlc.arg(kinds)::text[])
  AND status IN ('queued', 'processing', 'waiting_model', 'waiting_assets', 'retry_wait', 'paused');

-- name: DeleteVideoTranscripts :execrows
DELETE FROM video_transcripts WHERE video_id = sqlc.arg(video_id);

-- Nested shorts reference their chapter. Remove them first.
-- name: DeleteContextShortsForVideo :execrows
DELETE FROM context_windows
WHERE video_id = sqlc.arg(video_id)
  AND parent_id IS NOT NULL;

-- name: DeleteContextWindowsForVideo :execrows
DELETE FROM context_windows WHERE video_id = sqlc.arg(video_id);

-- name: DeleteContextWindowSetsForVideo :execrows
DELETE FROM context_window_sets WHERE video_id = sqlc.arg(video_id);

-- name: DeleteSpeakerTurnsForVideo :execrows
DELETE FROM speaker_turns WHERE video_id = sqlc.arg(video_id);

-- name: DeleteAudioEventSetsForVideo :execrows
DELETE FROM audio_event_sets WHERE video_id = sqlc.arg(video_id);
