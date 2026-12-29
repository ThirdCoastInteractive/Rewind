-- A restart or the last caption landing before a worker restart can leave
-- an open recording without a follow-on. Only recover idle lanes.
-- name: ListIdleLiveAnalysis :many
SELECT v.id,
       NOT EXISTS (SELECT 1 FROM ml_jobs j WHERE j.video_id=v.id AND j.kind='diarize'
                   AND j.status IN ('queued','processing','waiting_assets','waiting_model','retry_wait','paused')) AS need_speakers,
       NOT EXISTS (SELECT 1 FROM ml_jobs j WHERE j.video_id=v.id AND j.kind='context_windows'
                   AND j.status IN ('queued','processing','waiting_assets','waiting_model','retry_wait','paused')) AS need_context
FROM videos v
WHERE v.ingest_open AND v.playable_through >= sqlc.arg(min_playable)::float8
  AND v.video_path IS NOT NULL AND btrim(v.video_path)<>''
  AND EXISTS (SELECT 1 FROM download_jobs d WHERE d.video_id=v.id AND d.status='processing');

-- name: GetLiveSpeakerState :one
SELECT state FROM live_speaker_state WHERE video_id = sqlc.arg(video_id);

-- name: UpsertLiveSpeakerState :exec
INSERT INTO live_speaker_state (video_id, state)
VALUES (sqlc.arg(video_id), sqlc.arg(state))
ON CONFLICT(video_id) DO UPDATE SET state = EXCLUDED.state, updated_at = now();

-- name: DeleteLiveSpeakerState :exec
DELETE FROM live_speaker_state WHERE video_id = sqlc.arg(video_id);

-- name: ListLiveContextJobs :many
SELECT prompt_version, status, transcript_hash FROM ml_jobs
WHERE video_id = sqlc.arg(video_id) AND kind = 'context_windows' AND input_hash LIKE 'live-context:%';

-- name: MarkReplacedLiveContextStale :exec
UPDATE context_windows cw SET stale=true, updated_at=now()
FROM context_window_sets s
WHERE s.id=cw.set_id AND cw.video_id=sqlc.arg(video_id) AND NOT cw.stale AND cw.origin='generated'
  AND NOT (cw.override_title OR cw.override_summary OR cw.override_bounds)
  AND cw.set_id <> sqlc.arg(except_set_id)
  AND (s.input_hash=sqlc.arg(input_hash) OR
      (s.prompt_version LIKE 'context-open-prefix-v1%' AND s.input_hash NOT LIKE 'live-context:%'
       AND cw.start_ts >= sqlc.arg(start_ts)::float8 AND cw.start_ts < sqlc.arg(end_ts)::float8));

-- GetLiveAnalysisProgress reads only small revision and coverage fields, never the
-- full transcript JSON or thousands of ML job rows on an SSE update.
-- name: GetLiveAnalysisProgress :one
SELECT v.ingest_open, COALESCE(v.playable_through,0)::float8 AS playable,
       COALESCE(t.coverage, '[]'::jsonb)::jsonb AS coverage,
       COALESCE(extract(epoch FROM t.updated_at)*1000000,0)::bigint AS transcript_rev,
       COALESCE(extract(epoch FROM st.updated_at)*1000000,0)::bigint AS speaker_rev,
       COALESCE(ls.state->'coverage','[]'::jsonb)::jsonb AS speaker_coverage,
       COALESCE(ls.state->>'source','')::text AS speaker_source,
       COALESCE(v.video_path,'')::text AS video_path,
       COALESCE((SELECT max(w.end_ts) FROM context_windows w JOIN context_window_sets s ON s.id=w.set_id
                 WHERE w.video_id=v.id AND NOT w.stale AND s.input_hash LIKE 'live-context:%'),0)::float8 AS context_end
FROM videos v
LEFT JOIN LATERAL (
    SELECT coverage, updated_at FROM video_transcripts
    WHERE video_id=v.id AND lang::text NOT LIKE '%-x-ytauto'
    ORDER BY CASE WHEN lang::text='en' THEN 0 ELSE 1 END,lang LIMIT 1
) t ON TRUE
LEFT JOIN speaker_turns st ON st.video_id=v.id
LEFT JOIN live_speaker_state ls ON ls.video_id=v.id
WHERE v.id=sqlc.arg(video_id);

-- name: GetLiveTranscriptTail :one
SELECT jsonb_path_query_array(cues, '$[*] ? (@.end >= $from)',
       jsonb_build_object('from', sqlc.arg(since_s)::float8))::jsonb AS cues
FROM video_transcripts WHERE video_id=sqlc.arg(video_id) AND lang::text NOT LIKE '%-x-ytauto'
ORDER BY CASE WHEN lang::text='en' THEN 0 ELSE 1 END,lang LIMIT 1;
