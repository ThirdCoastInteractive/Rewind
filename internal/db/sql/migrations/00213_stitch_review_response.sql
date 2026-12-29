-- +goose Up
ALTER TABLE stitch_projects
    ADD COLUMN review_note_version bigint NOT NULL DEFAULT 0,
    ADD COLUMN review_response text NOT NULL DEFAULT '',
    ADD COLUMN review_response_revision bigint;

-- +goose Down
ALTER TABLE stitch_projects
    DROP COLUMN review_response_revision,
    DROP COLUMN review_response,
    DROP COLUMN review_note_version;
