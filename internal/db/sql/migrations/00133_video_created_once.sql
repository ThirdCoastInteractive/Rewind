-- +goose Up
-- One video.created row per archived file. The partial unique index rejects a
-- second event for the same video. The insert is idempotent.

CREATE UNIQUE INDEX IF NOT EXISTS domain_events_video_created_uidx
    ON domain_events (video_id)
    WHERE type = 'video.created' AND video_id IS NOT NULL;

INSERT INTO domain_events (type, video_id, data)
SELECT
    'video.created',
    v.id,
    jsonb_strip_nulls(jsonb_build_object(
        'video_id', v.id::text,
        'title', v.title,
        'source_url', v.src,
        'creator_id', COALESCE(v.show_creator_id, ch.creator_id)::text,
        'channel_id', v.channel_row_id::text,
        'duration_s', v.duration_seconds,
        'published_at', to_char(v.upload_date, 'YYYY-MM-DD')
    ))
FROM videos v
LEFT JOIN channels ch ON ch.id = v.channel_row_id
WHERE NOT EXISTS (
      SELECT 1
      FROM domain_events e
      WHERE e.type = 'video.created'
        AND e.video_id = v.id
  )
  AND v.video_path IS NOT NULL
  AND btrim(v.video_path) <> ''
ON CONFLICT (video_id) WHERE type = 'video.created' AND video_id IS NOT NULL
DO NOTHING;

-- +goose Down
DROP INDEX IF EXISTS domain_events_video_created_uidx;
