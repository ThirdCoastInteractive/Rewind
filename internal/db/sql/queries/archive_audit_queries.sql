-- Rotate through masters by primary key. Materialize the page before probing
-- evidence so the last healthy row never causes a full-catalog rescan.
-- name: ArchiveAnalysisPage :many
WITH page AS MATERIALIZED (
    SELECT v.id, v.created_at, v.duration_seconds, v.automation_hold
    FROM videos v
    WHERE v.id > sqlc.arg(after_id)::uuid AND v.deleted_at IS NULL
      AND v.storage_purge_claimed_at IS NULL AND NOT v.ingest_open
      AND v.media <> 'metadata' AND v.duration_seconds > 0 AND btrim(v.video_path) <> ''
    ORDER BY v.id LIMIT sqlc.arg(page_size)::int
)
SELECT p.id, p.created_at,
       (COALESCE(p.automation_hold->'kinds','[]'::jsonb) = '[]'::jsonb
        AND t.video_id IS NOT NULL
        AND (sqlc.arg(catchup)::boolean OR p.created_at > now()-interval '7 days'
             OR EXISTS (SELECT 1 FROM context_window_sets s WHERE s.video_id=p.id)
             OR EXISTS (SELECT 1 FROM clips c WHERE c.video_id=p.id)
             OR EXISTS (SELECT 1 FROM requested_video_context r WHERE r.video_id=p.id)
             OR EXISTS (SELECT 1 FROM ml_jobs j WHERE j.video_id=p.id AND j.kind='context_windows'))
        AND NOT EXISTS (SELECT 1 FROM ml_jobs j WHERE j.video_id=p.id
          AND j.kind IN ('transcribe','diarize','audio_events','context_windows')
          AND j.status IN ('processing','paused'))
        AND NOT EXISTS (SELECT 1 FROM download_jobs d WHERE d.video_id=p.id AND d.status IN ('processing','queued','cancelled'))
        AND (NOT t.analysis_ready
             OR (sqlc.arg(speakers)::boolean AND NOT EXISTS (SELECT 1 FROM speaker_turns st WHERE st.video_id=p.id))
             OR (sqlc.arg(sound)::boolean AND NOT EXISTS (SELECT 1 FROM audio_event_sets a WHERE a.video_id=p.id AND a.status='succeeded'))
             OR EXISTS (SELECT 1 FROM live_speaker_state l WHERE l.video_id=p.id AND COALESCE(l.state->>'archive','')<>'')
             OR COALESCE((SELECT sum(w.end_ts-w.start_ts) FROM context_windows w
                          WHERE w.video_id=p.id AND NOT w.stale AND w.kind='window'),0) < p.duration_seconds * 0.95
             OR NOT EXISTS (SELECT 1 FROM context_windows w WHERE w.video_id=p.id AND NOT w.stale AND w.kind='window'
                            AND w.end_ts >= p.duration_seconds * 0.95)
             OR EXISTS (SELECT 1 FROM ml_jobs j WHERE j.video_id=p.id AND j.kind='transcribe'
                       AND j.status='succeeded' AND NOT j.repair_transcript
                       AND (j.range_end IS NOT NULL OR j.transcript_hash LIKE 'archive-gap-v1:%' OR j.transcript_hash LIKE 'archive-sidecar-v1:%')
                       AND NOT EXISTS (SELECT 1 FROM context_window_sets s WHERE s.video_id=p.id
                                       AND s.status='succeeded' AND s.updated_at >= j.updated_at))
             OR (t.source IN ('yt_auto','yt_manual') AND p.duration_seconds >= 1800
                 AND COALESCE(pg_column_size(t.cues),0)<4096)))::boolean AS inspect
FROM page p
LEFT JOIN LATERAL (
    SELECT tr.video_id,tr.analysis_ready,tr.source,tr.cues FROM video_transcripts tr
    WHERE tr.video_id=p.id AND tr.lang::text NOT LIKE '%-x-ytauto'
    ORDER BY CASE WHEN tr.lang::text='en' THEN 0 ELSE 1 END, tr.lang LIMIT 1
) t ON true
ORDER BY p.id;

-- Only one recovery per stable input. Recheck pause, cancellation and source
-- state at insert time, including work started while measuring coverage.
-- name: EnqueueArchiveAnalysisRepair :execrows
INSERT INTO ml_jobs(video_id,kind,status,priority,transcript_hash,model_digest,prompt_version)
SELECT v.id,sqlc.arg(kind)::text,'queued',sqlc.arg(priority)::int,sqlc.arg(transcript_hash)::text,'',sqlc.arg(prompt_version)::text
FROM videos v
WHERE v.id=sqlc.arg(video_id) AND v.deleted_at IS NULL AND v.storage_purge_claimed_at IS NULL
  AND NOT v.ingest_open AND v.duration_seconds=sqlc.arg(duration)::int AND btrim(v.video_path)<>''
  AND COALESCE(v.automation_hold->'kinds','[]'::jsonb)='[]'::jsonb
  AND NOT EXISTS (SELECT 1 FROM runtime_settings WHERE key='ml.paused' AND value='true'::jsonb)
  AND NOT EXISTS (SELECT 1 FROM ml_jobs pending WHERE pending.kind=sqlc.arg(kind)::text
                  AND pending.status IN ('queued','processing','waiting_model','waiting_assets','retry_wait')
                  AND (pending.transcript_hash LIKE 'archive-gap-v1:%' OR pending.transcript_hash LIKE 'archive-sidecar-v1:%'
                       OR pending.prompt_version LIKE '%:retry:' || pending.video_id::text)
                  OFFSET 23 LIMIT 1)
  AND NOT EXISTS (SELECT 1 FROM download_jobs d WHERE d.video_id=v.id AND d.status IN ('processing','queued','cancelled'))
  AND NOT EXISTS (SELECT 1 FROM ml_jobs j WHERE j.video_id=v.id AND j.kind=sqlc.arg(kind)::text
                  AND j.prompt_version=sqlc.arg(prompt_version)::text AND j.transcript_hash=sqlc.arg(transcript_hash)::text)
  AND NOT EXISTS (SELECT 1 FROM ml_jobs j WHERE j.video_id=v.id
      AND j.kind IN ('transcribe',sqlc.arg(kind)::text)
      AND j.status IN ('queued','processing','waiting_model','waiting_assets','retry_wait','paused','cancelled'))
  AND EXISTS (SELECT 1 FROM video_transcripts t WHERE t.id=sqlc.arg(transcript_id) AND t.video_id=v.id
              AND t.updated_at=sqlc.arg(transcript_updated_at)::timestamptz)
ON CONFLICT DO NOTHING;
