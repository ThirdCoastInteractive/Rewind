-- +goose Up
-- finish_partial asks the downloader to stop a running capture and archive
-- the media already on disk. RecoverStuckDownloadJobs must not requeue these
-- rows: a restart would keep recording a live stream the user already ended.
ALTER TABLE download_jobs
    ADD COLUMN IF NOT EXISTS finish_partial BOOLEAN NOT NULL DEFAULT FALSE;

-- +goose Down
ALTER TABLE download_jobs DROP COLUMN IF EXISTS finish_partial;
