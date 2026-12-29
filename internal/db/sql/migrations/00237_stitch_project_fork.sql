-- +goose Up
-- forked_from is a copy of another stitch project. It is not the short-in-long parent.
ALTER TABLE stitch_projects
    ADD COLUMN forked_from uuid REFERENCES stitch_projects (id) ON DELETE SET NULL;

CREATE INDEX stitch_projects_forked_from_idx
    ON stitch_projects (forked_from)
    WHERE forked_from IS NOT NULL;

-- A fork, its parent, its descendants, and its siblings can retime the same
-- source ranges. A new project with the same ranges is still existing_work.
DROP FUNCTION stitch_same_work(uuid);
-- +goose StatementBegin
CREATE FUNCTION stitch_same_work(target uuid)
RETURNS TABLE (
    project_id uuid,
    youtube_video_id text,
    state text,
    overlap_us bigint,
    project_us bigint,
    other_us bigint,
    range_start_us bigint,
    range_end_us bigint
)
LANGUAGE sql STABLE AS $$
    WITH RECURSIVE up AS (
        SELECT id, forked_from, 0 AS depth
        FROM stitch_projects
        WHERE id = target
        UNION ALL
        SELECT parent.id, parent.forked_from, up.depth + 1
        FROM stitch_projects parent
        JOIN up ON parent.id = up.forked_from
        WHERE up.forked_from IS NOT NULL
          AND up.depth < 16
    ),
    fork_root AS (
        SELECT id FROM up ORDER BY depth DESC LIMIT 1
    ),
    fork_family AS (
        SELECT id, 0 AS depth FROM fork_root
        UNION ALL
        SELECT child.id, fork_family.depth + 1
        FROM stitch_projects child
        JOIN fork_family ON child.forked_from = fork_family.id
        WHERE fork_family.depth < 16
    ),
    bumpers AS (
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
    others AS (
        SELECT p.id AS project_id,
            COALESCE(p.youtube_video_id, '') AS youtube_video_id,
            COALESCE(span.video_id, live.video_id) AS video_id,
            COALESCE(span.coverage, live.coverage) AS coverage
        FROM stitch_projects p
        LEFT JOIN youtube_upload_spans span ON span.project_id = p.id
        LEFT JOIN stitch_source_coverage live
            ON live.project_id = p.id
           AND NOT EXISTS (SELECT 1 FROM youtube_upload_spans taken WHERE taken.project_id = p.id)
        WHERE p.id <> target
          AND NOT EXISTS (SELECT 1 FROM fork_family family WHERE family.id = p.id)
          AND COALESCE(p.review_status, '') <> 'dropped'
          AND COALESCE(span.video_id, live.video_id) IS NOT NULL
          AND NOT EXISTS (
              SELECT 1 FROM bumpers b
              WHERE b.video_id = COALESCE(span.video_id, live.video_id)
          )
    ),
    other_total AS (
        SELECT o.project_id,
            SUM((SELECT COALESCE(SUM(upper(piece) - lower(piece)), 0)::bigint
                 FROM unnest(o.coverage) AS piece))::bigint AS other_us
        FROM others o
        GROUP BY o.project_id
    ),
    hits AS (
        SELECT o.project_id,
            o.youtube_video_id,
            o.video_id,
            (SELECT COALESCE(SUM(upper(piece) - lower(piece)), 0)::bigint
             FROM unnest(mine.coverage * o.coverage) AS piece) AS video_overlap_us,
            (SELECT COALESCE(MIN(lower(piece)), 0)::bigint
             FROM unnest(mine.coverage * o.coverage) AS piece) AS video_start_us,
            (SELECT COALESCE(MAX(upper(piece)), 0)::bigint
             FROM unnest(mine.coverage * o.coverage) AS piece) AS video_end_us,
            mine.coverage <@ o.coverage AS contained
        FROM mine
        JOIN others o ON o.video_id = mine.video_id AND o.coverage && mine.coverage
    ),
    by_project AS (
        SELECT hits.project_id,
            MAX(hits.youtube_video_id) AS youtube_video_id,
            SUM(hits.video_overlap_us)::bigint AS overlap_us,
            other_total.other_us,
            MIN(hits.video_start_us)::bigint AS range_start_us,
            MAX(hits.video_end_us)::bigint AS range_end_us,
            BOOL_AND(hits.contained)
                AND NOT EXISTS (
                    SELECT 1 FROM mine m
                    WHERE NOT EXISTS (
                        SELECT 1 FROM hits h
                        WHERE h.project_id = hits.project_id AND h.video_id = m.video_id AND h.contained
                    )
                ) AS contained
        FROM hits
        JOIN other_total ON other_total.project_id = hits.project_id
        GROUP BY hits.project_id, other_total.other_us
    ),
    scored AS (
        SELECT by_project.project_id,
            by_project.youtube_video_id,
            by_project.overlap_us,
            mine_total.us AS project_us,
            by_project.other_us,
            by_project.range_start_us,
            by_project.range_end_us,
            CASE
                WHEN by_project.contained
                 AND mine_total.us * 2 < by_project.other_us
                 AND NOT stitch_project_is_short(by_project.project_id)
                    THEN ''
                WHEN by_project.overlap_us * 2 > by_project.other_us THEN 'existing_work'
                ELSE 'overlap_needs_override'
            END AS state
        FROM by_project
        CROSS JOIN mine_total
        WHERE mine_total.us > 0
          AND by_project.overlap_us::float8 / mine_total.us > 0.5
    )
    SELECT scored.project_id, scored.youtube_video_id, scored.state,
        scored.overlap_us, scored.project_us, scored.other_us,
        scored.range_start_us, scored.range_end_us
    FROM scored
    WHERE scored.state <> ''
    ORDER BY scored.overlap_us DESC,
        CASE scored.state WHEN 'existing_work' THEN 0 ELSE 1 END,
        scored.project_id
    LIMIT 1;
$$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION stitch_same_work(uuid);
-- +goose StatementBegin
CREATE FUNCTION stitch_same_work(target uuid)
RETURNS TABLE (
    project_id uuid,
    youtube_video_id text,
    state text,
    overlap_us bigint,
    project_us bigint,
    other_us bigint,
    range_start_us bigint,
    range_end_us bigint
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
    others AS (
        SELECT p.id AS project_id,
            COALESCE(p.youtube_video_id, '') AS youtube_video_id,
            COALESCE(span.video_id, live.video_id) AS video_id,
            COALESCE(span.coverage, live.coverage) AS coverage
        FROM stitch_projects p
        LEFT JOIN youtube_upload_spans span ON span.project_id = p.id
        LEFT JOIN stitch_source_coverage live
            ON live.project_id = p.id
           AND NOT EXISTS (SELECT 1 FROM youtube_upload_spans taken WHERE taken.project_id = p.id)
        WHERE p.id <> target
          AND COALESCE(p.review_status, '') <> 'dropped'
          AND COALESCE(span.video_id, live.video_id) IS NOT NULL
          AND NOT EXISTS (
              SELECT 1 FROM bumpers b
              WHERE b.video_id = COALESCE(span.video_id, live.video_id)
          )
    ),
    other_total AS (
        SELECT o.project_id,
            SUM((SELECT COALESCE(SUM(upper(piece) - lower(piece)), 0)::bigint
                 FROM unnest(o.coverage) AS piece))::bigint AS other_us
        FROM others o
        GROUP BY o.project_id
    ),
    hits AS (
        SELECT o.project_id,
            o.youtube_video_id,
            o.video_id,
            (SELECT COALESCE(SUM(upper(piece) - lower(piece)), 0)::bigint
             FROM unnest(mine.coverage * o.coverage) AS piece) AS video_overlap_us,
            (SELECT COALESCE(MIN(lower(piece)), 0)::bigint
             FROM unnest(mine.coverage * o.coverage) AS piece) AS video_start_us,
            (SELECT COALESCE(MAX(upper(piece)), 0)::bigint
             FROM unnest(mine.coverage * o.coverage) AS piece) AS video_end_us,
            mine.coverage <@ o.coverage AS contained
        FROM mine
        JOIN others o ON o.video_id = mine.video_id AND o.coverage && mine.coverage
    ),
    by_project AS (
        SELECT hits.project_id,
            MAX(hits.youtube_video_id) AS youtube_video_id,
            SUM(hits.video_overlap_us)::bigint AS overlap_us,
            other_total.other_us,
            MIN(hits.video_start_us)::bigint AS range_start_us,
            MAX(hits.video_end_us)::bigint AS range_end_us,
            BOOL_AND(hits.contained)
                AND NOT EXISTS (
                    SELECT 1 FROM mine m
                    WHERE NOT EXISTS (
                        SELECT 1 FROM hits h
                        WHERE h.project_id = hits.project_id AND h.video_id = m.video_id AND h.contained
                    )
                ) AS contained
        FROM hits
        JOIN other_total ON other_total.project_id = hits.project_id
        GROUP BY hits.project_id, other_total.other_us
    ),
    scored AS (
        SELECT by_project.project_id,
            by_project.youtube_video_id,
            by_project.overlap_us,
            mine_total.us AS project_us,
            by_project.other_us,
            by_project.range_start_us,
            by_project.range_end_us,
            CASE
                WHEN by_project.contained
                 AND mine_total.us * 2 < by_project.other_us
                 AND NOT stitch_project_is_short(by_project.project_id)
                    THEN ''
                WHEN by_project.overlap_us * 2 > by_project.other_us THEN 'existing_work'
                ELSE 'overlap_needs_override'
            END AS state
        FROM by_project
        CROSS JOIN mine_total
        WHERE mine_total.us > 0
          AND by_project.overlap_us::float8 / mine_total.us > 0.5
    )
    SELECT scored.project_id, scored.youtube_video_id, scored.state,
        scored.overlap_us, scored.project_us, scored.other_us,
        scored.range_start_us, scored.range_end_us
    FROM scored
    WHERE scored.state <> ''
    ORDER BY scored.overlap_us DESC,
        CASE scored.state WHEN 'existing_work' THEN 0 ELSE 1 END,
        scored.project_id
    LIMIT 1;
$$;
-- +goose StatementEnd
DROP INDEX IF EXISTS stitch_projects_forked_from_idx;
ALTER TABLE stitch_projects DROP COLUMN IF EXISTS forked_from;
