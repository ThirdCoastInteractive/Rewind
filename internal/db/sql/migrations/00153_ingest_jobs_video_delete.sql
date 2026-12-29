-- +goose Up
-- Library delete nulls ingest_jobs.video_id in the same transaction.
-- ON DELETE SET NULL covers any other path that deletes the video row.
ALTER TABLE ingest_jobs DROP CONSTRAINT ingest_jobs_video_id_fkey;
ALTER TABLE ingest_jobs
    ADD CONSTRAINT ingest_jobs_video_id_fkey
    FOREIGN KEY (video_id) REFERENCES videos(id) ON DELETE SET NULL;

-- +goose Down
ALTER TABLE ingest_jobs DROP CONSTRAINT ingest_jobs_video_id_fkey;
ALTER TABLE ingest_jobs
    ADD CONSTRAINT ingest_jobs_video_id_fkey
    FOREIGN KEY (video_id) REFERENCES videos(id);
