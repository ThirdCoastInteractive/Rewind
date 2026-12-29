-- name: EnqueueTranscription :one
INSERT INTO ml_jobs(video_id,kind,status,priority,transcript_hash,model_digest,prompt_version,range_start,range_end)
VALUES(sqlc.arg(video_id),'transcribe','queued',10,sqlc.arg(request_key),'',sqlc.arg(prompt_version),sqlc.narg(range_start),sqlc.narg(range_end))
ON CONFLICT(video_id,kind,transcript_hash,model_digest,prompt_version,input_hash)
DO UPDATE SET video_id=EXCLUDED.video_id
RETURNING *;

-- ReconcileArchiveCaptions fills a bounded transcription queue independently of asset catchup.
-- name: ReconcileArchiveCaptions :execrows
WITH available AS (
    SELECT GREATEST(0, sqlc.arg(queue_limit)::int - count(*))::int AS slots
    FROM ml_jobs j WHERE j.kind = 'transcribe'
      AND j.status IN ('queued', 'processing', 'retry_wait', 'waiting_model', 'waiting_assets')
), candidates AS (
    SELECT c.video_id, c.state, c.created_at
    FROM archive_caption_coverage c JOIN videos v ON v.id = c.video_id
    WHERE c.state IN ('missing', 'needs_recovery')
      AND NOT EXISTS (SELECT 1 FROM runtime_settings WHERE key = 'ml.paused' AND value = 'true'::jsonb)
    ORDER BY (c.created_at >= now() - interval '24 hours') DESC, c.created_at, c.video_id
    LIMIT (SELECT slots FROM available) FOR NO KEY UPDATE OF v SKIP LOCKED
)
INSERT INTO ml_jobs(video_id, kind, status, priority, transcript_hash, model_digest, prompt_version)
SELECT c.video_id, 'transcribe', 'queued',
       CASE WHEN c.created_at >= now() - interval '24 hours' THEN sqlc.arg(fresh_priority)::int ELSE sqlc.arg(backlog_priority)::int END,
       '', '', CASE WHEN c.state = 'missing' THEN sqlc.arg(first_prompt)::text ELSE sqlc.arg(recovery_prompt)::text END
FROM candidates c
ON CONFLICT DO NOTHING;

-- GetArchiveCaptionState returns the status of a closed video with a saved file.
-- name: GetArchiveCaptionState :one
SELECT state::text FROM archive_caption_coverage WHERE video_id = sqlc.arg(video_id);

-- CountArchiveCaptionStates summarizes caption coverage across archived masters.
-- name: CountArchiveCaptionStates :many
SELECT state::text, count(*)::bigint AS n FROM archive_caption_coverage GROUP BY state ORDER BY state;

-- name: ListTranscriptCoverage :many
SELECT lang,coverage,updated_at FROM video_transcripts WHERE video_id=sqlc.arg(video_id) AND lang::text NOT LIKE '%-x-ytauto' ORDER BY lang;

-- name: UpsertPartialTranscript :exec
INSERT INTO video_transcripts(video_id,lang,format,text,search,raw,cues,coverage,source)
VALUES(sqlc.arg(video_id),sqlc.arg(lang),'vtt',sqlc.arg(text),to_tsvector('simple',sqlc.arg(text)),'',sqlc.arg(cues),sqlc.arg(coverage),'whisper')
ON CONFLICT(video_id,lang) DO UPDATE SET text=EXCLUDED.text,search=EXCLUDED.search,cues=EXCLUDED.cues,raw='',coverage=EXCLUDED.coverage,source='whisper',updated_at=now()
WHERE video_transcripts.coverage IS NOT NULL
   OR lower(btrim(video_transcripts.text)) IN (
        '[no audio]', '(no audio)', 'no audio',
        '[blank_audio]', '[blank audio]', '(blank_audio)',
        '[silence]', '(silence)', 'silence'
      )
   OR (
        video_transcripts.coverage IS NULL
        AND EXCLUDED.coverage IS NOT NULL
        AND jsonb_typeof(EXCLUDED.coverage) = 'array'
        AND jsonb_array_length(EXCLUDED.coverage) > 0
      );

-- name: RepairVideoDuration :exec
UPDATE videos SET duration_seconds=sqlc.arg(duration_seconds) WHERE id=sqlc.arg(id) AND (duration_seconds IS NULL OR duration_seconds<=0);
