-- +goose NO TRANSACTION
-- +goose Up
-- The partial index and the worker share the same classification. Rebuild
-- the index in the same migration as any future change to this function.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION archive_ml_recovery_reason(job_kind text, failure text, waiting text)
RETURNS text LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE
        WHEN job_kind = 'transcribe' AND failure = 'parse whisper JSON: failed to read audio data'
            THEN 'empty audio detection updated'
        WHEN job_kind IN ('context_windows','clip_judgment')
             AND (failure LIKE 'invalid provider judgment:%'
                  OR failure LIKE 'judgment "%'
                  OR failure LIKE 'unexpected judgment "%')
            THEN 'invalid clip judgment'
        WHEN failure LIKE '%SQLSTATE 58030%'
            THEN 'storage I/O recovered'
        WHEN job_kind IN ('speech_tone','face_index','visual_index','diarize','audio_events')
             AND (failure LIKE '%runtime is down:%' OR failure LIKE '%connect: connection refused%'
                  OR failure LIKE '%connection reset by peer%' OR failure LIKE '%": EOF'
                  OR (job_kind = 'speech_tone' AND failure = 'waiting_model: textcls models not installed'))
            THEN 'inference service recovered'
        WHEN job_kind = 'clip_judgment' AND waiting = 'yield' AND failure LIKE 'attempt cap: yielded to %'
            THEN 'previous GPU yield cap'
        WHEN job_kind IN ('diarize','audio_events','visual_index','context_windows')
             AND failure LIKE '%invalid cue interval %'
            THEN 'invalid transcript cue handling updated'
    END
$$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS ml_jobs_archive_recoverable_idx
    ON ml_jobs(kind, video_id)
    WHERE status = 'failed' AND archive_ml_recovery_reason(kind, last_error, wait_reason) IS NOT NULL;

-- Only these three columns are needed to select and order face work.
CREATE INDEX CONCURRENTLY IF NOT EXISTS videos_face_candidates_idx
    ON videos(channel_row_id, id) INCLUDE (created_at)
    WHERE media = 'file' AND duration_seconds > 0;

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS videos_face_candidates_idx;
DROP INDEX CONCURRENTLY IF EXISTS ml_jobs_archive_recoverable_idx;
DROP FUNCTION IF EXISTS archive_ml_recovery_reason(text, text, text);
