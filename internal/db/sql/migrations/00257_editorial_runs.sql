-- +goose Up
CREATE TABLE editorial_runs (
 job_id uuid NOT NULL REFERENCES editorial_jobs(id) ON DELETE CASCADE,
 run_id uuid PRIMARY KEY REFERENCES agent_runs(id) ON DELETE CASCADE,
 joined_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX editorial_runs_job ON editorial_runs(job_id,joined_at DESC);

-- +goose Down
DROP TABLE editorial_runs;
