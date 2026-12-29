-- +goose Up
CREATE TABLE editorial_observations (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 project_id uuid NOT NULL REFERENCES stitch_projects(id) ON DELETE CASCADE,
 revision bigint NOT NULL,
 actor text NOT NULL,
 author_id uuid REFERENCES users(id) ON DELETE SET NULL,
 human boolean NOT NULL,
 category text NOT NULL CHECK (category IN ('framing','rendered_audio','editorial_context','platform','monetization','rights')),
 status text NOT NULL CHECK (status IN ('reviewed','concern','confirmed')),
 start_us bigint NOT NULL CHECK(start_us>=0),
 end_us bigint NOT NULL CHECK(end_us>start_us),
 note text NOT NULL CHECK(length(trim(note)) > 0),
 review_version text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 CHECK(status <> 'confirmed' OR (human AND category='framing'))
);
CREATE INDEX editorial_observations_review ON editorial_observations(project_id,revision,id DESC);
-- +goose Down
DROP TABLE editorial_observations;
