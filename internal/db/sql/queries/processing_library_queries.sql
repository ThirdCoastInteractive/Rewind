-- name: ListProcessingActivity :many
SELECT * FROM (
    SELECT m.id, m.kind::text AS kind, m.status::text AS status, m.updated_at,
           v.title AS title, ('/videos/' || v.id::text)::text AS source_url,
           m.attempts, m.last_error::text AS last_error
    FROM ml_jobs m JOIN videos v ON v.id=m.video_id
    WHERE m.status NOT IN ('succeeded', 'cancelled')
    UNION ALL
    SELECT i.id, 'ingest'::text, i.status::text, i.updated_at,
           COALESCE(v.title, d.url)::text, ('/jobs/' || d.id::text)::text,
           i.attempts, COALESCE(i.last_error,'')::text
    FROM ingest_jobs i JOIN download_jobs d ON d.id=i.download_job_id
    LEFT JOIN videos v ON v.id=d.video_id
    WHERE i.status::text NOT IN ('completed', 'succeeded', 'cancelled')
) activity
ORDER BY CASE WHEN status='processing' THEN 0 WHEN status='failed' THEN 1 ELSE 2 END,
         updated_at DESC, id
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: ListActiveIngestActivity :many
SELECT i.id,
       COALESCE(NULLIF(btrim(i.asset_scope), ''), 'all')::text AS scope,
       i.status::text AS status,
       i.updated_at,
       COALESCE(v.title, d.url)::text AS title,
       CASE WHEN v.id IS NOT NULL THEN '/videos/' || v.id::text ELSE '/jobs/' || d.id::text END::text AS source_url,
       i.attempts,
       COALESCE(i.last_error, '')::text AS last_error
FROM ingest_jobs i
JOIN download_jobs d ON d.id = i.download_job_id
LEFT JOIN videos v ON v.id = d.video_id
WHERE i.status::text NOT IN ('completed', 'succeeded', 'cancelled')
ORDER BY CASE WHEN i.status::text = 'processing' THEN 0 WHEN i.status::text = 'failed' THEN 1 ELSE 2 END,
         i.updated_at DESC, i.id
LIMIT sqlc.arg(row_limit);

-- name: GetProcessingWindowCounts :one
SELECT count(*) AS windows,
       count(*) FILTER (WHERE kind = 'short') AS shorts,
       count(*) FILTER (WHERE kind = 'short' AND boundary_quality IN ('waveform','manual')) AS refined
FROM context_windows WHERE video_id = sqlc.arg(video_id) AND NOT stale;

-- name: CountProcessingClipJudgments :one
-- The uncorrelated scalar subquery computes the current fingerprint once per video.
SELECT count(DISTINCT cw.id)
FROM context_windows cw JOIN context_window_analyses a ON a.window_id = cw.id
WHERE cw.video_id = sqlc.arg(video_id) AND NOT cw.stale AND a.status = 'succeeded'
  AND a.start_ts = cw.start_ts AND a.end_ts = cw.end_ts
  AND a.transcript_hash = (SELECT transcript_fingerprint(sqlc.arg(video_id)));

-- name: CountProcessingSpeechScores :one
SELECT count(*) FROM speech_scores WHERE video_id = sqlc.arg(video_id);

-- name: GetProcessingSpeakerSummary :one
SELECT source_fingerprint, turn_hash,
       CASE WHEN jsonb_typeof(turns) = 'array' THEN jsonb_array_length(turns) ELSE 0 END::int AS turn_count
FROM speaker_turns WHERE video_id = sqlc.arg(video_id);

-- name: GetProcessingTranscript :one
SELECT text, COALESCE(cues->0->>'text', '')::text AS first_cue_text, analysis_ready FROM video_transcripts
WHERE video_id = sqlc.arg(video_id) AND lang::text NOT LIKE '%-x-ytauto'
ORDER BY CASE WHEN lang::text = 'en' THEN 0 ELSE 1 END, lang LIMIT 1;
