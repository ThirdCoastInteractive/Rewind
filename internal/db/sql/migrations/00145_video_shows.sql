-- +goose Up
-- Explicit video/show links are canonical. The legacy videos.show_creator_id
-- remains a compatibility cache for callers that still read the old column.
CREATE TABLE video_shows (
    video_id UUID NOT NULL REFERENCES videos(id) ON DELETE CASCADE,
    show_creator_id UUID NOT NULL REFERENCES creators(id) ON DELETE CASCADE,
    source TEXT NOT NULL DEFAULT 'manual' CHECK (source IN ('manual', 'auto')),
    confidence REAL NULL CHECK (confidence IS NULL OR (confidence >= 0 AND confidence <= 1)),
    episode_number INTEGER NULL CHECK (episode_number IS NULL OR episode_number > 0),
    episode_date DATE NULL,
    created_by TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (video_id, show_creator_id)
);

CREATE INDEX video_shows_show_video_idx ON video_shows (show_creator_id, video_id);

INSERT INTO video_shows (video_id, show_creator_id, source, created_by)
SELECT id, show_creator_id, 'manual', 'migration:00145'
FROM videos
WHERE show_creator_id IS NOT NULL
ON CONFLICT (video_id, show_creator_id) DO NOTHING;

-- Explicit rows win as a set. Channel ownership is only the fallback when
-- there are no explicit rows for that video. Callers still apply their usual
-- video/channel visibility and tenant filters to this resolver view.
CREATE VIEW effective_video_shows AS
    SELECT vs.video_id, vs.show_creator_id, vs.source, vs.confidence,
           vs.episode_number, vs.episode_date, vs.created_by, vs.created_at
    FROM video_shows vs
    UNION ALL
    SELECT v.id, ch.creator_id, 'channel'::TEXT, NULL::REAL,
           NULL::INTEGER, NULL::DATE, ''::TEXT, NULL::TIMESTAMPTZ
    FROM videos v
    JOIN channels ch ON ch.id = v.channel_row_id
    WHERE ch.creator_id IS NOT NULL
      AND NOT EXISTS (SELECT 1 FROM video_shows vs WHERE vs.video_id = v.id);

-- +goose Down
DROP VIEW IF EXISTS effective_video_shows;
DROP INDEX IF EXISTS video_shows_show_video_idx;
DROP TABLE IF EXISTS video_shows;
