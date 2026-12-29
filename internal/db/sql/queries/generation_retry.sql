-- name: EnqueueGenerationRetry :one
INSERT INTO ml_jobs(video_id,kind,status,priority,transcript_hash,model_digest,prompt_version,range_start,range_end,retry_instructions,repair_transcript)
VALUES(sqlc.arg(video_id),sqlc.arg(kind),'queued',10,sqlc.arg(transcript_hash),'',sqlc.arg(prompt_version),sqlc.narg(range_start),sqlc.narg(range_end),sqlc.arg(retry_instructions),sqlc.arg(repair_transcript))
RETURNING *;

-- A burst of source corrections needs one chapter refresh after the last
-- edit. Keep the existing chapters readable and leave active leases alone.
-- name: CoalesceRepairChapters :exec
WITH fresh AS (
    SELECT j.id, j.video_id, j.transcript_hash
    FROM ml_jobs j JOIN videos v ON v.id = j.video_id
    WHERE j.id = sqlc.arg(job_id) AND NOT v.ingest_open
      AND j.kind = 'context_windows' AND j.status = 'queued'
      AND j.retry_instructions = '' AND j.prompt_version LIKE '%:retry:%'
), obsolete AS (
    UPDATE ml_jobs old SET status = 'superseded',
        last_error = 'transcript fingerprint changed', updated_at = now()
    FROM fresh f
    WHERE old.video_id = f.video_id AND old.kind = 'context_windows'
      AND old.status IN ('queued','waiting_model','waiting_assets','retry_wait')
      AND old.transcript_hash <> f.transcript_hash AND old.retry_instructions = ''
      AND old.prompt_version LIKE '%:retry:%' AND old.input_hash NOT LIKE 'live-context:%'
)
UPDATE ml_jobs pending SET retry_at = clock_timestamp() + interval '90 seconds'
FROM fresh f WHERE pending.id = f.id AND EXISTS (
    SELECT 1 FROM context_window_sets s WHERE s.video_id = f.video_id AND s.status = 'succeeded'
);

-- name: ReplaceTranscriptCues :execrows
UPDATE video_transcripts SET text=sqlc.arg(text), search=to_tsvector('simple',sqlc.arg(text)), cues=sqlc.arg(cues),raw='',updated_at=now()
WHERE video_id=sqlc.arg(video_id) AND lang=sqlc.arg(lang);

-- name: BackupTranscriptRepair :exec
INSERT INTO transcript_repair_backups(job_id,transcript)
SELECT sqlc.arg(job_id),to_jsonb(t) FROM video_transcripts t
WHERE video_id=sqlc.arg(video_id) AND lang=sqlc.arg(lang)
ON CONFLICT(job_id) DO NOTHING;

-- name: LockTranscriptRepair :exec
SELECT video_id FROM video_transcripts WHERE video_id=sqlc.arg(video_id) FOR UPDATE;

-- name: GetRepairedVideoTranscript :one
WITH video_backups AS MATERIALIZED (
    SELECT l.lang, b.transcript FROM ml_jobs j
    JOIN transcript_repair_backups b ON b.job_id=j.id
    LEFT JOIN transcript_repair_languages l ON l.job_id=b.job_id
    WHERE j.video_id=sqlc.arg(video_id)
)
SELECT t.* FROM video_transcripts t
WHERE t.video_id=sqlc.arg(video_id) AND t.lang::text NOT LIKE '%-x-ytauto' AND EXISTS (
    SELECT 1 FROM video_backups b WHERE COALESCE(b.lang,b.transcript->>'lang')=t.lang::text
)
ORDER BY CASE WHEN t.lang::text='en' THEN 0 ELSE 1 END,t.lang LIMIT 1;

-- name: GetRepairedVideoTranscriptCues :one
WITH video_backups AS MATERIALIZED (
    SELECT l.lang, b.transcript FROM ml_jobs j
    JOIN transcript_repair_backups b ON b.job_id=j.id
    LEFT JOIN transcript_repair_languages l ON l.job_id=b.job_id
    WHERE j.video_id=sqlc.arg(video_id)
)
SELECT t.cues FROM video_transcripts t
WHERE t.video_id=sqlc.arg(video_id) AND t.lang::text NOT LIKE '%-x-ytauto' AND EXISTS (
    SELECT 1 FROM video_backups b WHERE COALESCE(b.lang,b.transcript->>'lang')=t.lang::text
)
ORDER BY CASE WHEN t.lang::text='en' THEN 0 ELSE 1 END,t.lang LIMIT 1;

-- name: TranscriptRepairPublished :one
SELECT EXISTS(SELECT 1 FROM transcript_repair_backups WHERE job_id=sqlc.arg(job_id));

-- name: TranscriptRangeState :one
-- Checking a proposed range does not require loading prior job payloads.
SELECT v.duration_seconds, COALESCE(transcript_fingerprint(v.id), '')::text AS fingerprint,
       EXISTS (SELECT 1 FROM ml_jobs j WHERE j.video_id=v.id AND j.kind='transcribe'
               AND j.status IN ('queued','processing')) AS busy
FROM videos v WHERE v.id=sqlc.arg(video_id) AND v.media <> 'metadata' AND v.deleted_at IS NULL;

-- name: HasActiveContextJob :one
SELECT EXISTS (SELECT 1 FROM ml_jobs WHERE video_id=sqlc.arg(video_id)
               AND kind='context_windows' AND status IN ('queued','processing')) AS busy;
