-- name: CoverageEpisodes :many
SELECT v.id,v.title,COALESCE(NULLIF(v.playable_through,0),v.duration_seconds,0)::float8 AS duration,
       EXISTS(SELECT 1 FROM stitch_bumper_videos() b WHERE b=v.id)::boolean AS bumper
FROM videos v
WHERE v.deleted_at IS NULL
  AND (sqlc.narg(workspace)::uuid IS NULL OR v.tenant_id=sqlc.narg(workspace)::uuid)
  AND (v.id=sqlc.narg(episode)::uuid OR
       (sqlc.narg(episode)::uuid IS NULL AND NOT v.ingest_open AND v.media<>'metadata' AND NULLIF(v.video_path,'') IS NOT NULL
        AND (v.channel_row_id=sqlc.narg(channel_uuid)::uuid
          OR (sqlc.narg(channel_uuid)::uuid IS NULL AND v.uploader=sqlc.arg(channel_name)::text))))
  AND (sqlc.arg(topic)::text='' OR v.id IN (
       SELECT video_id FROM video_transcripts
       -- Avoid phrase-position truncation on multi-hour transcripts. The
       -- literal phrase is verified against eligible ranges in Go.
       WHERE search @@ plainto_tsquery('simple',sqlc.arg(topic)::text)
       UNION ALL
       SELECT video_id FROM context_windows
       WHERE NOT stale AND search @@ plainto_tsquery('simple',sqlc.arg(topic)::text)
  ))
ORDER BY v.upload_date DESC NULLS LAST,v.created_at DESC,v.id
LIMIT sqlc.arg(page_size)::integer OFFSET sqlc.arg(page_offset)::integer;

-- name: CoverageProjects :many
SELECT c.video_id,c.project_id,c.coverage,c.posted,p.review_status,(p.archived_at IS NOT NULL)::boolean AS archived,
       CASE WHEN p.created_by=sqlc.arg(viewer)::uuid OR EXISTS (
         SELECT 1 FROM stitch_project_grants g WHERE g.project_id=p.id AND g.user_id=sqlc.arg(viewer)::uuid)
       THEN COALESCE(p.review_note,'') ELSE '' END::text AS reason,
       EXISTS(SELECT 1 FROM youtube_upload_spans y WHERE y.project_id=p.id)::boolean AS snapshot
FROM stitch_source_coverage c JOIN stitch_projects p ON p.id=c.project_id
WHERE c.video_id=ANY(sqlc.arg(ids)::uuid[]);

-- name: CoveragePublished :many
SELECT s.* FROM youtube_upload_spans s JOIN stitch_projects p ON p.id=s.project_id
WHERE s.video_id=ANY(sqlc.arg(ids)::uuid[])
  AND (COALESCE(p.youtube_video_id,'')<>'' OR EXISTS(
      SELECT 1 FROM youtube_uploads u WHERE u.project_id=p.id AND u.status='uploaded' AND u.deleted_at IS NULL));

-- name: CoverageExclusions :many
SELECT c.video_id,c.start_ts::float8 AS start_at,c.end_ts::float8 AS end_at,
       CASE WHEN c.archived_at IS NOT NULL THEN 'archived' ELSE 'draft' END::text AS kind,
       CASE WHEN c.archived_at IS NOT NULL THEN 'Archived clip' ELSE '' END::text AS reason
FROM clips c
WHERE c.video_id=ANY(sqlc.arg(ids)::uuid[])
UNION ALL
SELECT d.source_video_id,d.start_us::float8/1000000,d.end_us::float8/1000000,'dropped',d.reason
FROM discards d WHERE d.source_video_id=ANY(sqlc.arg(ids)::uuid[]) AND d.restored_at IS NULL
  AND d.item_type <> 'layout' AND d.owner_id=sqlc.arg(viewer)::uuid::text
UNION ALL
SELECT z.video_id,z.start_seconds,z.end_seconds,'excluded','Processing exclusion'
FROM video_processing_deadzones z WHERE z.video_id=ANY(sqlc.arg(ids)::uuid[])
UNION ALL
SELECT x.video_id,x.start_seconds,x.end_seconds,'claimed','Active range claim'
FROM clip_range_claims x WHERE x.video_id=ANY(sqlc.arg(ids)::uuid[]) AND x.expires_at>now();

-- name: CoverageTranscript :many
SELECT v.id, COALESCE((SELECT jsonb_agg(cue - 'words' ORDER BY ord)
 FROM jsonb_array_elements(vt.cues) WITH ORDINALITY AS c(cue,ord)), '[]'::jsonb)::jsonb AS cues
FROM videos v JOIN LATERAL (
 SELECT t.cues FROM video_transcripts t WHERE t.video_id=v.id
 ORDER BY (t.lang::text='en') DESC, t.lang::text LIMIT 1
) vt ON true WHERE v.id=ANY(sqlc.arg(ids)::uuid[]);

-- name: CoverageWindows :many
WITH fingerprints AS MATERIALIZED (
 SELECT v.id, transcript_fingerprint(v.id) AS hash
 FROM videos v WHERE v.id=ANY(sqlc.arg(ids)::uuid[])
 AND EXISTS (SELECT 1 FROM context_windows c WHERE c.video_id=v.id AND NOT c.stale AND c.set_id IS NOT NULL)
)
SELECT w.video_id,w.start_ts,w.end_ts,w.kind,w.title,w.summary,w.topics,w.hook
FROM context_windows w JOIN videos v ON v.id=w.video_id
LEFT JOIN context_window_sets s ON s.id=w.set_id
LEFT JOIN fingerprints f ON f.id=w.video_id
WHERE w.video_id=ANY(sqlc.arg(ids)::uuid[]) AND NOT w.stale
 AND (CASE WHEN s.id IS NOT NULL THEN s.transcript_hash=f.hash ELSE w.transcript_version=v.transcript_version END)
ORDER BY w.video_id,w.start_ts,w.end_ts,w.id;

-- name: CoverageEvents :many
SELECT a.video_id,m.kind,m.start_ts,m.end_ts,m.score_peak
FROM (SELECT DISTINCT ON (video_id) id,video_id FROM audio_event_sets
 WHERE video_id=ANY(sqlc.arg(ids)::uuid[]) AND status='succeeded' ORDER BY video_id,created_at DESC,id) a
JOIN media_events m ON m.set_id=a.id
WHERE m.kind IN ('laughter','laugh','applause','shout','shouting','cheering','volume_spike')
ORDER BY a.video_id,m.start_ts;

-- name: CoverageTurns :many
SELECT video_id,turns FROM speaker_turns WHERE video_id=ANY(sqlc.arg(ids)::uuid[]);
