-- +goose Up
-- Auto chapters copy videos.archived_by. A metadata row has no archiver.
-- created_by is provenance for a person who placed a marker, not a requirement
-- for a chapter parsed from the description.
ALTER TABLE markers ALTER COLUMN created_by DROP NOT NULL;

-- +goose Down
ALTER TABLE markers ALTER COLUMN created_by SET NOT NULL;
