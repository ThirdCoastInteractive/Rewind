-- +goose Up
-- A cover sweep records the project revision, selected cover revision,
-- operation, and input it examined. The same tuple is not rendered again.

CREATE TABLE stitch_cover_sweeps (
    project_id uuid NOT NULL,
    project_revision bigint NOT NULL,
    cover_revision integer NOT NULL,
    operation text NOT NULL,
    input_version text NOT NULL,
    thumbnail_id uuid,
    examined_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, project_revision, cover_revision, operation, input_version)
);

-- +goose Down
DROP TABLE IF EXISTS stitch_cover_sweeps;
