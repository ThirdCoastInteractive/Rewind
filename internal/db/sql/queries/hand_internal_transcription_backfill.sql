-- name: ListWordTimingCandidates :many
-- Choose the same primary track as wordalign.Load. Avoid reading held/open
-- sources and decoding unrelated backup JSON for multilingual recordings.
SELECT v.id, v.title, v.held, v.playable_through, v.duration_seconds,
    v.video_path, v.ingest_open, (vt.video_id IS NOT NULL)::boolean AS has_transcript, vt.cues
FROM (
    SELECT id, title, playable_through, duration_seconds, video_path, ingest_open,
        COALESCE(automation_hold->'kinds' ?| ARRAY['all','align_words','transcribe'], false)::boolean AS held
    FROM videos
    WHERE deleted_at IS NULL AND media <> 'metadata' AND (sqlc.narg(video_id)::uuid IS NULL OR id=sqlc.narg(video_id))
) v
LEFT JOIN LATERAL (
    SELECT t.video_id, t.cues
    FROM video_transcripts t
    WHERE t.video_id=v.id AND t.lang::text NOT LIKE '%-x-ytauto'
        AND NOT v.held AND NOT v.ingest_open
    ORDER BY CASE WHEN count(*) OVER () > 1 THEN EXISTS (
        -- Keep the language extraction above the indexed per-video join.
        SELECT 1 FROM (
            SELECT b.transcript FROM ml_jobs j JOIN transcript_repair_backups b ON b.job_id=j.id
            WHERE j.video_id=t.video_id OFFSET 0
        ) b WHERE b.transcript->>'lang'=t.lang::text
    ) ELSE false END DESC, CASE WHEN t.lang::text='en' THEN 0 ELSE 1 END, t.lang
    LIMIT 1
) vt ON true
ORDER BY v.id;

-- name: BackfillInspectWordTimings :many
SELECT lang::text, cues FROM video_transcripts WHERE video_id=$1 AND lang::text NOT LIKE '%-x-ytauto' ORDER BY CASE WHEN lang::text='en' THEN 0 ELSE 1 END, lang;
