-- +goose Up
-- One budget per project revision and failure class. A new export job does not
-- start that budget over. The per-row claim cap of five stays.

CREATE TABLE stitch_export_attempts (
    project_id uuid NOT NULL,
    project_revision bigint NOT NULL,
    failure_class text NOT NULL,
    error_text text NOT NULL DEFAULT '',
    attempts integer NOT NULL DEFAULT 0,
    status text NOT NULL DEFAULT 'open',
    person_reason text NOT NULL DEFAULT '',
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, project_revision, failure_class, error_text),
    CONSTRAINT stitch_export_attempts_status CHECK (status IN ('open', 'needs_attention'))
);

-- +goose Down
DROP TABLE IF EXISTS stitch_export_attempts;
