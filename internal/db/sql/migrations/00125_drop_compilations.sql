-- +goose Up
-- Compilations were a second timeline beside Stitch. Stitch projects stay.
DROP TABLE IF EXISTS compilation_execution_segments;
DROP TABLE IF EXISTS compilation_executions;
DROP TABLE IF EXISTS compilation_plan_segments;
DROP TABLE IF EXISTS compilation_plans;
DROP FUNCTION IF EXISTS notify_compilation_change();

-- +goose Down
CREATE TABLE compilation_plans (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    created_by UUID NOT NULL REFERENCES users(id),
    creator_id UUID REFERENCES creators(id) ON DELETE SET NULL,
    source_query TEXT NOT NULL DEFAULT '',
    title TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'draft',
    revision INTEGER NOT NULL DEFAULT 1,
    estimated_duration DOUBLE PRECISION NOT NULL DEFAULT 0,
    stitch_project_id UUID REFERENCES stitch_projects(id) ON DELETE SET NULL,
    stitch_job_id UUID REFERENCES stitch_jobs(id) ON DELETE SET NULL,
    last_error TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT compilation_plans_status_check CHECK (status IN ('draft', 'waiting_media', 'ready', 'rendering', 'complete', 'failed'))
);

CREATE TABLE compilation_plan_segments (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    plan_id UUID NOT NULL REFERENCES compilation_plans(id) ON DELETE CASCADE,
    position INTEGER NOT NULL,
    video_id UUID NOT NULL REFERENCES videos(id) ON DELETE CASCADE,
    start_ts DOUBLE PRECISION NOT NULL,
    end_ts DOUBLE PRECISION NOT NULL,
    context_window_id UUID REFERENCES context_windows(id) ON DELETE SET NULL,
    match_evidence JSONB NOT NULL DEFAULT '{}'::JSONB,
    selection_rationale TEXT NOT NULL DEFAULT '',
    media_ready BOOLEAN NOT NULL DEFAULT FALSE,
    failure_state TEXT NOT NULL DEFAULT '',
    download_job_id UUID REFERENCES download_jobs(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT compilation_segment_bounds_check CHECK (start_ts >= 0 AND end_ts > start_ts),
    UNIQUE (plan_id, position)
);
CREATE INDEX compilation_plans_creator_idx ON compilation_plans (creator_id, updated_at DESC);
CREATE INDEX compilation_segments_plan_idx ON compilation_plan_segments (plan_id, position);

CREATE TABLE compilation_executions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    plan_id uuid NOT NULL REFERENCES compilation_plans(id),
    revision integer NOT NULL,
    created_by uuid NOT NULL REFERENCES users(id),
    title text NOT NULL,
    status text NOT NULL DEFAULT 'waiting_media' CHECK (status IN ('waiting_media', 'rendering', 'complete', 'failed')),
    stitch_project_id uuid REFERENCES stitch_projects(id) ON DELETE SET NULL,
    stitch_job_id uuid REFERENCES stitch_jobs(id) ON DELETE SET NULL,
    last_error text NOT NULL DEFAULT '',
    next_check timestamptz NOT NULL DEFAULT now(),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (plan_id, revision)
);

CREATE TABLE compilation_execution_segments (
    execution_id uuid NOT NULL REFERENCES compilation_executions(id),
    position integer NOT NULL,
    video_id uuid NOT NULL REFERENCES videos(id) ON DELETE CASCADE,
    start_ts double precision NOT NULL,
    end_ts double precision NOT NULL,
    evidence jsonb NOT NULL,
    rationale text NOT NULL,
    download_job_id uuid REFERENCES download_jobs(id),
    PRIMARY KEY (execution_id, position)
);
CREATE INDEX compilation_executions_pending ON compilation_executions (next_check) WHERE status IN ('waiting_media', 'rendering');

-- +goose StatementBegin
CREATE FUNCTION notify_compilation_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN PERFORM pg_notify('compilation_changed', ''); RETURN NULL; END $$;
-- +goose StatementEnd
CREATE TRIGGER compilation_execution_notify
    AFTER INSERT OR UPDATE ON compilation_executions
    FOR EACH ROW EXECUTE FUNCTION notify_compilation_change();
