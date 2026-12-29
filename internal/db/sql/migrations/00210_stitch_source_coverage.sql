-- +goose Up
-- Source footage is a set of time ranges on each video. A GiST index answers
-- "how much of this project is already inside a posted upload" without scanning
-- project JSON. A shared end card is a few seconds of one range.

CREATE EXTENSION IF NOT EXISTS btree_gist;

CREATE TABLE stitch_source_coverage (
    project_id uuid NOT NULL REFERENCES stitch_projects(id) ON DELETE CASCADE,
    video_id uuid NOT NULL,
    coverage int8multirange NOT NULL,
    PRIMARY KEY (project_id, video_id),
    CONSTRAINT stitch_source_coverage_not_empty CHECK (coverage <> '{}'::int8multirange)
);

CREATE INDEX stitch_source_coverage_overlap_idx
    ON stitch_source_coverage USING gist (video_id, coverage);

-- +goose StatementBegin
CREATE FUNCTION stitch_source_coverage_refresh(project uuid) RETURNS void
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

-- +goose StatementBegin
CREATE FUNCTION stitch_source_coverage_trigger() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM stitch_source_coverage_refresh(NEW.id);
    RETURN NEW;
END $$;
-- +goose StatementEnd

CREATE TRIGGER stitch_projects_source_coverage
    AFTER INSERT OR UPDATE OF document, segments ON stitch_projects
    FOR EACH ROW EXECUTE FUNCTION stitch_source_coverage_trigger();

-- More than half of the checked project's own source time must already sit
-- inside one posted upload. The denominator is that project, not the shorter
-- shared video, so an end card cannot qualify by itself.
-- +goose StatementBegin
CREATE FUNCTION stitch_posted_overlap(target uuid) RETURNS uuid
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

SELECT stitch_source_coverage_refresh(id) FROM stitch_projects;

-- +goose Down
DROP TRIGGER IF EXISTS stitch_projects_source_coverage ON stitch_projects;
DROP FUNCTION IF EXISTS stitch_source_coverage_trigger();
DROP FUNCTION IF EXISTS stitch_posted_overlap(uuid);
DROP FUNCTION IF EXISTS stitch_source_coverage_refresh(uuid);
DROP TABLE IF EXISTS stitch_source_coverage;
