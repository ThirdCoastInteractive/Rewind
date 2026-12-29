-- +goose Up
CREATE TABLE ml_job_recoveries (
    job_id uuid PRIMARY KEY REFERENCES ml_jobs(id) ON DELETE CASCADE,
    reason text NOT NULL,
    recovered_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE ml_job_recoveries;
