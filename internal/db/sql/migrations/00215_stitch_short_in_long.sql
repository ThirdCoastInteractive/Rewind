-- +goose Up
-- A portrait short is meant to be cut from a posted landscape episode.
-- Those matches are not duplicates and are not warnings. A short that
-- repeats another posted short still counts. Same shape rule as the
-- calendar: width > 0 and height > width.

-- +goose StatementBegin
CREATE FUNCTION stitch_project_is_short(project uuid) RETURNS boolean
LANGUAGE sql STABLE AS $$
    SELECT COALESCE((
        SELECT (p.document->>'width') ~ '^[0-9]+$'
           AND (p.document->>'height') ~ '^[0-9]+$'
           AND (p.document->>'width')::numeric > 0
           AND (p.document->>'height')::numeric > (p.document->>'width')::numeric
        FROM stitch_projects p
        WHERE p.id = project
    ), false);
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION stitch_footage_overlap(target uuid)
RETURNS TABLE (
    project_id uuid,
    overlap_us bigint,
    project_us bigint,
    fraction float8,
    video_id uuid,
    video_title text
)
LANGUAGE sql STABLE AS $$
    WITH bumpers AS (
        SELECT stitch_bumper_videos() AS video_id
    ),
    target_short AS (
        SELECT stitch_project_is_short(target) AS is_short
    ),
    mine AS (
        SELECT c.video_id, c.coverage
        FROM stitch_source_coverage c
        WHERE c.project_id = target
          AND NOT EXISTS (SELECT 1 FROM bumpers b WHERE b.video_id = c.video_id)
    ),
    mine_total AS (
        SELECT COALESCE(SUM(upper(piece) - lower(piece)), 0)::bigint AS us
        FROM mine
        CROSS JOIN LATERAL unnest(mine.coverage) AS piece
    ),
    hits AS (
        SELECT other.project_id,
            mine.video_id,
            (SELECT COALESCE(SUM(upper(piece) - lower(piece)), 0)::bigint
             FROM unnest(mine.coverage * other.coverage) AS piece) AS video_overlap_us
        FROM mine
        JOIN LATERAL (
            SELECT o.project_id, o.coverage
            FROM stitch_source_coverage o
            WHERE o.posted
              AND o.video_id = mine.video_id
              AND o.coverage && mine.coverage
              AND o.project_id <> target
              AND (
                  NOT (SELECT is_short FROM target_short)
                  OR stitch_project_is_short(o.project_id)
              )
        ) AS other ON true
    ),
    by_project AS (
        SELECT hits.project_id, SUM(hits.video_overlap_us)::bigint AS overlap_us
        FROM hits
        GROUP BY hits.project_id
    ),
    best AS (
        SELECT by_project.project_id,
            by_project.overlap_us,
            mine_total.us AS project_us,
            CASE WHEN mine_total.us > 0
                THEN by_project.overlap_us::float8 / mine_total.us
                ELSE 0
            END AS fraction
        FROM by_project
        CROSS JOIN mine_total
        WHERE mine_total.us > 0
          AND (
              by_project.overlap_us::float8 / mine_total.us > 0.5
              OR by_project.overlap_us >= 90000000
          )
        ORDER BY by_project.overlap_us DESC, by_project.project_id
        LIMIT 1
    ),
    top_video AS (
        SELECT hits.video_id
        FROM hits
        JOIN best ON best.project_id = hits.project_id
        ORDER BY hits.video_overlap_us DESC, hits.video_id
        LIMIT 1
    )
    SELECT best.project_id, best.overlap_us, best.project_us, best.fraction,
        top_video.video_id, COALESCE(v.title, '')
    FROM best
    JOIN top_video ON true
    LEFT JOIN videos v ON v.id = top_video.video_id;
$$;
-- +goose StatementEnd

-- Drop stored block marks that were only a short inside a posted long-form.
UPDATE calendar_items AS item
SET duplicate_of = NULL
WHERE item.duplicate_of IS NOT NULL
  AND item.project_id IS NOT NULL
  AND stitch_posted_overlap(item.project_id) IS NULL;

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION stitch_footage_overlap(target uuid)
RETURNS TABLE (
    project_id uuid,
    overlap_us bigint,
    project_us bigint,
    fraction float8,
    video_id uuid,
    video_title text
)
LANGUAGE sql STABLE AS $$
    WITH bumpers AS (
        SELECT stitch_bumper_videos() AS video_id
    ),
    mine AS (
        SELECT c.video_id, c.coverage
        FROM stitch_source_coverage c
        WHERE c.project_id = target
          AND NOT EXISTS (SELECT 1 FROM bumpers b WHERE b.video_id = c.video_id)
    ),
    mine_total AS (
        SELECT COALESCE(SUM(upper(piece) - lower(piece)), 0)::bigint AS us
        FROM mine
        CROSS JOIN LATERAL unnest(mine.coverage) AS piece
    ),
    hits AS (
        SELECT other.project_id,
            mine.video_id,
            (SELECT COALESCE(SUM(upper(piece) - lower(piece)), 0)::bigint
             FROM unnest(mine.coverage * other.coverage) AS piece) AS video_overlap_us
        FROM mine
        JOIN LATERAL (
            SELECT o.project_id, o.coverage
            FROM stitch_source_coverage o
            WHERE o.posted
              AND o.video_id = mine.video_id
              AND o.coverage && mine.coverage
              AND o.project_id <> target
        ) AS other ON true
    ),
    by_project AS (
        SELECT hits.project_id, SUM(hits.video_overlap_us)::bigint AS overlap_us
        FROM hits
        GROUP BY hits.project_id
    ),
    best AS (
        SELECT by_project.project_id,
            by_project.overlap_us,
            mine_total.us AS project_us,
            CASE WHEN mine_total.us > 0
                THEN by_project.overlap_us::float8 / mine_total.us
                ELSE 0
            END AS fraction
        FROM by_project
        CROSS JOIN mine_total
        WHERE mine_total.us > 0
          AND (
              by_project.overlap_us::float8 / mine_total.us > 0.5
              OR by_project.overlap_us >= 90000000
          )
        ORDER BY by_project.overlap_us DESC, by_project.project_id
        LIMIT 1
    ),
    top_video AS (
        SELECT hits.video_id
        FROM hits
        JOIN best ON best.project_id = hits.project_id
        ORDER BY hits.video_overlap_us DESC, hits.video_id
        LIMIT 1
    )
    SELECT best.project_id, best.overlap_us, best.project_us, best.fraction,
        top_video.video_id, COALESCE(v.title, '')
    FROM best
    JOIN top_video ON true
    LEFT JOIN videos v ON v.id = top_video.video_id;
$$;
-- +goose StatementEnd

DROP FUNCTION IF EXISTS stitch_project_is_short(uuid);
