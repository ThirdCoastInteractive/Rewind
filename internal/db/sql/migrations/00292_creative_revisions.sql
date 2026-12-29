-- +goose Up
-- The head is the highest committed revision. Unique constraints serialize
-- competing changes, including a race to create a new production.
CREATE TABLE creative_revisions (
    owner_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    tenant_id uuid NOT NULL,
    project_id uuid NOT NULL,
    revision bigint NOT NULL CHECK (revision > 0),
    operation_key text NOT NULL,
    request_hash text NOT NULL,
    actor text NOT NULL,
    summary text NOT NULL,
    document jsonb NOT NULL,
    overview jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (owner_id, tenant_id, project_id, revision),
    UNIQUE (owner_id, tenant_id, project_id, operation_key)
);

-- Completed timeline conversions survive production undo. Their live export
-- state belongs to Stitch and never comes from an editable production field.
CREATE TABLE creative_timelines (
    owner_id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    project_id uuid NOT NULL,
    revision bigint NOT NULL,
    stitch_id uuid NOT NULL REFERENCES stitch_projects(id) ON DELETE CASCADE,
    origin text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (owner_id, tenant_id, project_id, stitch_id),
    FOREIGN KEY (owner_id, tenant_id, project_id, revision)
        REFERENCES creative_revisions(owner_id, tenant_id, project_id, revision) ON DELETE CASCADE
);
CREATE INDEX creative_timeline_stitch ON creative_timelines(stitch_id);

-- +goose Down
DROP TABLE creative_timelines;
DROP TABLE creative_revisions;
