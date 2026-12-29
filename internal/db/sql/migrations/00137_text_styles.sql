-- +goose Up
-- A show is a creators row. person_shows.show_creator_id points at it.
-- show_text_style is the show base. It does not live on a person.

ALTER TABLE creators
    ADD COLUMN show_text_style JSONB;

ALTER TABLE people
    ADD COLUMN text_style JSONB;

ALTER TABLE stitch_projects
    ADD COLUMN text_style JSONB,
    ADD COLUMN thumbnail_path TEXT;

-- +goose Down
ALTER TABLE stitch_projects
    DROP COLUMN IF EXISTS thumbnail_path,
    DROP COLUMN IF EXISTS text_style;

ALTER TABLE people
    DROP COLUMN IF EXISTS text_style;

ALTER TABLE creators
    DROP COLUMN IF EXISTS show_text_style;
