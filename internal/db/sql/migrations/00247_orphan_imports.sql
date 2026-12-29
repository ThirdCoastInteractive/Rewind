-- +goose Up
CREATE TABLE orphan_media_imports (
    path text PRIMARY KEY,
    size_bytes bigint NOT NULL,
    modified_ns bigint NOT NULL,
    ingest_job_id uuid NOT NULL REFERENCES ingest_jobs(id)
);
-- +goose Down
DROP TABLE orphan_media_imports;
