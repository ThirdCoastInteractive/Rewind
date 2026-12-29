-- +goose Up
-- Stitch export queue: lower priority is claimed first (default 100 keeps
-- created_at order). Shorts still jump a long job at the same priority.
-- Pause, concurrency, and the free-memory floor live on one control row.
ALTER TABLE stitch_jobs
    ADD COLUMN IF NOT EXISTS priority integer NOT NULL DEFAULT 100
        CHECK (priority BETWEEN 0 AND 1000);

COMMENT ON COLUMN stitch_jobs.priority IS
    'Lower number is claimed first. Default 100 keeps created_at order among equal priorities.';

CREATE INDEX IF NOT EXISTS idx_stitch_jobs_queue_priority
    ON stitch_jobs (priority, created_at)
    WHERE status = 'queued';

CREATE TABLE IF NOT EXISTS export_queue_control (
    id boolean PRIMARY KEY DEFAULT true CHECK (id),
    paused boolean NOT NULL DEFAULT false,
    concurrency integer NOT NULL DEFAULT 0 CHECK (concurrency BETWEEN 0 AND 32),
    memory_limit_bytes bigint NOT NULL DEFAULT 0 CHECK (memory_limit_bytes >= 0),
    updated_at timestamptz NOT NULL DEFAULT now()
);

INSERT INTO export_queue_control (id)
VALUES (true)
ON CONFLICT (id) DO NOTHING;

-- Portrait, 9:16, or a render under 60s. Missing duration is not a short.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION stitch_export_is_short(
    document_snapshot jsonb,
    render_options jsonb,
    segments jsonb,
    duration_seconds double precision,
    range_start_us bigint,
    range_end_us bigint
) RETURNS boolean
LANGUAGE sql
STABLE
AS $$
SELECT
    COALESCE((
        SELECT (w > 0 AND h > w)
            OR aspect IN ('9:16', '9/16')
            OR (w > 0 AND h > 0 AND abs((h / NULLIF(w, 0)) - (16.0 / 9.0)) <= 0.05)
        FROM (
            SELECT
                CASE
                    WHEN COALESCE(document_snapshot->>'width', '') ~ '^[0-9]+(\.[0-9]+)?$' THEN (document_snapshot->>'width')::double precision
                    WHEN COALESCE(render_options->>'width', '') ~ '^[0-9]+(\.[0-9]+)?$' THEN (render_options->>'width')::double precision
                    ELSE 0
                END AS w,
                CASE
                    WHEN COALESCE(document_snapshot->>'height', '') ~ '^[0-9]+(\.[0-9]+)?$' THEN (document_snapshot->>'height')::double precision
                    WHEN COALESCE(render_options->>'height', '') ~ '^[0-9]+(\.[0-9]+)?$' THEN (render_options->>'height')::double precision
                    ELSE 0
                END AS h,
                lower(COALESCE(NULLIF(document_snapshot->>'aspect_ratio', ''), NULLIF(render_options->>'aspect_ratio', ''), '')) AS aspect
        ) dims
    ), false)
    OR COALESCE(duration_seconds > 0 AND duration_seconds < 60, false)
    OR COALESCE(
        range_start_us IS NOT NULL AND range_end_us IS NOT NULL
        AND range_end_us > range_start_us
        AND (range_end_us - range_start_us) < 60000000,
        false
    )
    OR COALESCE((
        SELECT MAX(
            CASE
                WHEN COALESCE(elem->>'start_us', '') ~ '^[0-9]+(\.0+)?$'
                 AND COALESCE(elem->>'duration_us', '') ~ '^[0-9]+(\.0+)?$'
                THEN (elem->>'start_us')::numeric + (elem->>'duration_us')::numeric
                ELSE NULL
            END
        ) BETWEEN 1 AND 59999999
        FROM jsonb_array_elements(
            CASE WHEN jsonb_typeof(document_snapshot->'segments') = 'array' THEN document_snapshot->'segments' ELSE '[]'::jsonb END
        ) elem
    ), false)
    OR COALESCE((
        SELECT SUM(
            CASE
                WHEN COALESCE(elem->>'duration', '') ~ '^[0-9]+(\.[0-9]+)?$' THEN (elem->>'duration')::double precision
                ELSE 0
            END
        ) BETWEEN 0.001 AND 59.999
        FROM jsonb_array_elements(
            CASE WHEN jsonb_typeof(segments) = 'array' THEN segments ELSE '[]'::jsonb END
        ) elem
        WHERE COALESCE(jsonb_array_length(
            CASE WHEN jsonb_typeof(document_snapshot->'segments') = 'array' THEN document_snapshot->'segments' ELSE '[]'::jsonb END
        ), 0) = 0
    ), false);
$$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION IF EXISTS stitch_export_is_short(jsonb, jsonb, jsonb, double precision, bigint, bigint);
DROP INDEX IF EXISTS idx_stitch_jobs_queue_priority;
DROP TABLE IF EXISTS export_queue_control;
ALTER TABLE stitch_jobs DROP COLUMN IF EXISTS priority;
