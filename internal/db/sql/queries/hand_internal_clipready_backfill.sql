-- Queries moved out of internal/clipready/backfill.go.
-- The SQL text matches the previous Go statement.

-- source: videoCreatedExistsSQL
-- name: VideoCreatedExists :many
SELECT EXISTS (
    SELECT 1
    FROM domain_events
    WHERE type = 'video.created'
      AND video_id = $1
);

-- source: backfillVideoCreatedSQL
-- name: BackfillVideoCreated :execrows
INSERT INTO domain_events (type, video_id, data)
SELECT
    'video.created',
    v.id,
    jsonb_strip_nulls(jsonb_build_object(
        'video_id', v.id::text,
        'title', v.title,
        'source_url', v.src,
        'creator_id', (SELECT evs.show_creator_id::text FROM effective_video_shows evs WHERE evs.video_id=v.id ORDER BY evs.created_at NULLS LAST,evs.show_creator_id LIMIT 1),
        'channel_id', v.channel_row_id::text,
        'duration_s', v.duration_seconds,
        'published_at', to_char(v.upload_date, 'YYYY-MM-DD')
    ))
FROM videos v
WHERE NOT EXISTS (
      SELECT 1
      FROM domain_events e
      WHERE e.type = 'video.created'
        AND e.video_id = v.id
  )
  AND v.video_path IS NOT NULL
  AND btrim(v.video_path) <> ''
  AND v.created_at >= $1
ON CONFLICT DO NOTHING;
