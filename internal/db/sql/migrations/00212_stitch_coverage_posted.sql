-- +goose Up
-- A project is a duplicate only when more than half of its own non-bumper
-- source time already sits inside one posted upload. A share of at least 90
-- seconds is reported, and it does not block. A bumper is a video that appears
-- on at least 30 projects and never contributes more than 30 seconds to one
-- project. Posted coverage is marked on the row so the overlap probe is
-- video_id equality plus a range overlap against the partial GiST index.

ALTER TABLE stitch_source_coverage
    ADD COLUMN posted boolean NOT NULL DEFAULT false;

-- +goose StatementBegin
CREATE FUNCTION stitch_project_is_posted(project uuid) RETURNS boolean
LANGUAGE sql STABLE AS $$
    SELECT COALESCE((
        SELECT COALESCE(p.youtube_video_id, '') <> ''
            OR EXISTS (
                SELECT 1 FROM youtube_uploads u
                WHERE u.project_id = p.id AND u.status = 'uploaded'
            )
        FROM stitch_projects p
        WHERE p.id = project
    ), false);
$$;
-- +goose StatementEnd

UPDATE stitch_source_coverage AS c
SET posted = flag.posted
FROM (
    SELECT id, stitch_project_is_posted(id) AS posted
    FROM stitch_projects
) AS flag
WHERE flag.id = c.project_id
  AND c.posted IS DISTINCT FROM flag.posted;

DROP INDEX stitch_source_coverage_overlap_idx;
CREATE INDEX stitch_source_coverage_overlap_idx
    ON stitch_source_coverage USING gist (video_id, coverage)
    WHERE posted;

-- +goose StatementBegin
CREATE FUNCTION stitch_source_coverage_set_posted(project uuid) RETURNS void
LANGUAGE sql AS $$
    UPDATE stitch_source_coverage AS c
    SET posted = posted_now.flag
    FROM (SELECT stitch_project_is_posted(project) AS flag) AS posted_now
    WHERE c.project_id = project
      AND c.posted IS DISTINCT FROM posted_now.flag;
$$;
-- +goose StatementEnd

-- Picture ranges only. Caption and audio fields are ignored, so an autosave
-- that does not move a source range does not call the refresh.
-- +goose StatementBegin
CREATE FUNCTION stitch_source_segments_key(doc jsonb) RETURNS jsonb
LANGUAGE sql IMMUTABLE AS $$
    SELECT COALESCE((
        SELECT jsonb_agg(piece ORDER BY piece->>0, piece->>1, piece->>2)
        FROM (
            SELECT jsonb_build_array(seg->>'video_id', seg->>'source_in_us', seg->>'duration_us') AS piece
            FROM jsonb_array_elements(
                CASE WHEN doc IS NULL OR jsonb_typeof(doc->'segments') <> 'array'
                    THEN '[]'::jsonb
                    ELSE doc->'segments'
                END
            ) AS seg
            WHERE COALESCE(seg->>'type', '') IN ('', 'video', 'clip')
        ) AS pieces
    ), '[]'::jsonb);
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION stitch_source_coverage_refresh(project uuid) RETURNS void
LANGUAGE plpgsql AS $$
DECLARE
    posted_flag boolean;
BEGIN
    posted_flag := stitch_project_is_posted(project);
    WITH next AS (
        SELECT spans.video_id, range_agg(spans.span) AS coverage
        FROM (
            SELECT (seg->>'video_id')::uuid AS video_id,
                int8range(
                    (seg->>'source_in_us')::bigint,
                    ((seg->>'source_in_us')::numeric + (seg->>'duration_us')::numeric)::bigint
                ) AS span
            FROM stitch_projects p
            CROSS JOIN LATERAL jsonb_array_elements(
                CASE WHEN jsonb_typeof(p.document->'segments') = 'array'
                    THEN p.document->'segments' ELSE '[]'::jsonb END
            ) AS seg
            WHERE p.id = project
              AND COALESCE(seg->>'type', '') IN ('', 'video', 'clip')
              AND (seg->>'video_id') ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
              AND (seg->>'source_in_us') ~ '^[0-9]+$'
              AND (seg->>'duration_us') ~ '^[0-9]+$'
              AND (seg->>'duration_us')::numeric > 0
              AND (seg->>'source_in_us')::numeric + (seg->>'duration_us')::numeric <= 9223372036854775807
        ) AS spans
        GROUP BY spans.video_id
    ),
    written AS (
        INSERT INTO stitch_source_coverage (project_id, video_id, coverage, posted)
        SELECT project, next.video_id, next.coverage, posted_flag
        FROM next
        ON CONFLICT (project_id, video_id) DO UPDATE
            SET coverage = EXCLUDED.coverage,
                posted = EXCLUDED.posted
            WHERE stitch_source_coverage.coverage IS DISTINCT FROM EXCLUDED.coverage
               OR stitch_source_coverage.posted IS DISTINCT FROM EXCLUDED.posted
        RETURNING video_id
    )
    DELETE FROM stitch_source_coverage AS existing
    WHERE existing.project_id = project
      AND NOT EXISTS (SELECT 1 FROM next WHERE next.video_id = existing.video_id)
      AND (SELECT count(*) FROM written) >= 0;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION stitch_source_coverage_trigger() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE'
       AND stitch_source_segments_key(OLD.document) IS NOT DISTINCT FROM stitch_source_segments_key(NEW.document) THEN
        RETURN NEW;
    END IF;
    PERFORM stitch_source_coverage_refresh(NEW.id);
    RETURN NEW;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION stitch_projects_posted_trigger() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM stitch_source_coverage_set_posted(NEW.id);
    RETURN NEW;
END $$;
-- +goose StatementEnd

CREATE TRIGGER stitch_projects_posted_flag
    AFTER UPDATE OF youtube_video_id ON stitch_projects
    FOR EACH ROW
    WHEN (OLD.youtube_video_id IS DISTINCT FROM NEW.youtube_video_id)
    EXECUTE FUNCTION stitch_projects_posted_trigger();

-- +goose StatementBegin
CREATE FUNCTION stitch_uploads_posted_trigger() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP <> 'INSERT' AND OLD.project_id IS NOT NULL
       AND (TG_OP = 'DELETE' OR OLD.project_id IS DISTINCT FROM NEW.project_id) THEN
        PERFORM stitch_source_coverage_set_posted(OLD.project_id);
    END IF;
    IF TG_OP <> 'DELETE' AND NEW.project_id IS NOT NULL THEN
        PERFORM stitch_source_coverage_set_posted(NEW.project_id);
    END IF;
    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd

CREATE TRIGGER stitch_uploads_posted_flag
    AFTER INSERT OR UPDATE OR DELETE ON youtube_uploads
    FOR EACH ROW EXECUTE FUNCTION stitch_uploads_posted_trigger();

-- +goose StatementBegin
CREATE FUNCTION stitch_bumper_videos() RETURNS SETOF uuid
LANGUAGE sql STABLE AS $$
    SELECT span.video_id
    FROM (
        SELECT video_id,
            (SELECT COALESCE(SUM(upper(piece) - lower(piece)), 0)
             FROM unnest(coverage) AS piece) AS span_us
        FROM stitch_source_coverage
    ) AS span
    GROUP BY span.video_id
    HAVING count(*) >= 30
       AND max(span.span_us) <= 30000000;
$$;
-- +goose StatementEnd

-- One posted project: the largest shared time, then the smallest project id.
-- The video is the one that contributes the most of that share.
-- +goose StatementBegin
CREATE FUNCTION stitch_footage_overlap(target uuid)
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

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION stitch_posted_overlap(target uuid) RETURNS uuid
LANGUAGE sql STABLE AS $$
    SELECT project_id
    FROM stitch_footage_overlap(target)
    WHERE fraction > 0.5
    LIMIT 1;
$$;
-- +goose StatementEnd

ANALYZE stitch_source_coverage;

-- +goose Down
DROP TRIGGER IF EXISTS stitch_uploads_posted_flag ON youtube_uploads;
DROP TRIGGER IF EXISTS stitch_projects_posted_flag ON stitch_projects;
DROP FUNCTION IF EXISTS stitch_uploads_posted_trigger();
DROP FUNCTION IF EXISTS stitch_projects_posted_trigger();

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION stitch_posted_overlap(target uuid) RETURNS uuid
LANGUAGE sql STABLE AS $$
    WITH mine AS (
        SELECT video_id, coverage
        FROM stitch_source_coverage
        WHERE project_id = target
    ),
    mine_total AS (
        SELECT COALESCE(SUM(upper(piece) - lower(piece)), 0)::float8 AS us
        FROM mine
        CROSS JOIN LATERAL unnest(coverage) AS piece
    ),
    scored AS (
        SELECT other.project_id, SUM(hit.overlap_us) AS overlap_us
        FROM mine
        JOIN stitch_source_coverage other
            ON other.video_id = mine.video_id
           AND other.coverage && mine.coverage
           AND other.project_id <> target
        JOIN stitch_projects posted ON posted.id = other.project_id
           AND (
                COALESCE(posted.youtube_video_id, '') <> ''
                OR EXISTS (
                    SELECT 1 FROM youtube_uploads u
                    WHERE u.project_id = posted.id AND u.status = 'uploaded'
                )
           )
        CROSS JOIN LATERAL (
            SELECT COALESCE(SUM(upper(piece) - lower(piece)), 0)::float8 AS overlap_us
            FROM unnest(mine.coverage * other.coverage) AS piece
        ) hit
        GROUP BY other.project_id
    )
    SELECT scored.project_id
    FROM scored
    CROSS JOIN mine_total
    WHERE mine_total.us > 0
      AND scored.overlap_us / mine_total.us > 0.5
    ORDER BY scored.overlap_us DESC, scored.project_id
    LIMIT 1
$$;
-- +goose StatementEnd

DROP FUNCTION IF EXISTS stitch_footage_overlap(uuid);
DROP FUNCTION IF EXISTS stitch_bumper_videos();

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION stitch_source_coverage_trigger() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM stitch_source_coverage_refresh(NEW.id);
    RETURN NEW;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION stitch_source_coverage_refresh(project uuid) RETURNS void
LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM stitch_source_coverage WHERE project_id = project;
    INSERT INTO stitch_source_coverage (project_id, video_id, coverage)
    SELECT project, spans.video_id, range_agg(spans.span)
    FROM (
        SELECT (seg->>'video_id')::uuid AS video_id,
            int8range(
                (seg->>'source_in_us')::bigint,
                ((seg->>'source_in_us')::numeric + (seg->>'duration_us')::numeric)::bigint
            ) AS span
        FROM stitch_projects p
        CROSS JOIN LATERAL jsonb_array_elements(
            CASE WHEN jsonb_typeof(p.document->'segments') = 'array'
                THEN p.document->'segments' ELSE '[]'::jsonb END
        ) seg
        WHERE p.id = project
          AND COALESCE(seg->>'type', '') IN ('', 'video', 'clip')
          AND (seg->>'video_id') ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
          AND (seg->>'source_in_us') ~ '^[0-9]+$'
          AND (seg->>'duration_us') ~ '^[0-9]+$'
          AND (seg->>'duration_us')::numeric > 0
          AND (seg->>'source_in_us')::numeric + (seg->>'duration_us')::numeric <= 9223372036854775807
    ) spans
    GROUP BY spans.video_id;
END $$;
-- +goose StatementEnd

DROP FUNCTION IF EXISTS stitch_source_segments_key(jsonb);
DROP FUNCTION IF EXISTS stitch_source_coverage_set_posted(uuid);
DROP FUNCTION IF EXISTS stitch_project_is_posted(uuid);

DROP INDEX IF EXISTS stitch_source_coverage_overlap_idx;
ALTER TABLE stitch_source_coverage DROP COLUMN IF EXISTS posted;
CREATE INDEX stitch_source_coverage_overlap_idx
    ON stitch_source_coverage USING gist (video_id, coverage);
