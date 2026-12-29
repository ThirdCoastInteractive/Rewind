-- +goose Up
-- People, topics, and moments for long-running storylines.
-- Face identity stays in people. These rows are editorial subjects.

CREATE TABLE story_people (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL,
    aliases text[] NOT NULL DEFAULT '{}',
    description text NOT NULL DEFAULT '',
    wiki_page_id text NOT NULL DEFAULT '',
    image_url text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX story_people_name_idx ON story_people (lower(name));

CREATE TABLE story_topics (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    title text NOT NULL,
    slug text NOT NULL UNIQUE,
    summary text NOT NULL DEFAULT '',
    status text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'dormant', 'resolved')),
    wiki_page_id text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE story_moments (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    episode_id uuid NOT NULL REFERENCES videos(id) ON DELETE CASCADE,
    start_s double precision NOT NULL,
    end_s double precision NOT NULL,
    occurred_at timestamptz NOT NULL,
    title text NOT NULL,
    notes text NOT NULL DEFAULT '',
    transcript_excerpt text NOT NULL DEFAULT '',
    created_by text NOT NULL DEFAULT '',
    source_project_id uuid,
    search tsvector GENERATED ALWAYS AS (
        to_tsvector('english', coalesce(title, '') || ' ' || coalesce(notes, '') || ' ' || coalesce(transcript_excerpt, ''))
    ) STORED,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (end_s > start_s)
);
CREATE INDEX story_moments_episode_idx ON story_moments (episode_id, start_s, end_s);
CREATE INDEX story_moments_occurred_idx ON story_moments (occurred_at, id);
CREATE INDEX story_moments_search_idx ON story_moments USING gin (search);

CREATE TABLE story_moment_people (
    moment_id uuid NOT NULL REFERENCES story_moments(id) ON DELETE CASCADE,
    person_id uuid NOT NULL REFERENCES story_people(id) ON DELETE CASCADE,
    role text NOT NULL CHECK (role IN ('speaker', 'subject')),
    PRIMARY KEY (moment_id, person_id, role)
);
CREATE INDEX story_moment_people_person_idx ON story_moment_people (person_id, moment_id);

CREATE TABLE story_moment_topics (
    moment_id uuid NOT NULL REFERENCES story_moments(id) ON DELETE CASCADE,
    topic_id uuid NOT NULL REFERENCES story_topics(id) ON DELETE CASCADE,
    weight real NOT NULL DEFAULT 1,
    PRIMARY KEY (moment_id, topic_id)
);
CREATE INDEX story_moment_topics_topic_idx ON story_moment_topics (topic_id, moment_id);

CREATE TABLE story_topic_people (
    topic_id uuid NOT NULL REFERENCES story_topics(id) ON DELETE CASCADE,
    person_id uuid NOT NULL REFERENCES story_people(id) ON DELETE CASCADE,
    PRIMARY KEY (topic_id, person_id)
);

CREATE TABLE story_topic_relations (
    topic_id uuid NOT NULL REFERENCES story_topics(id) ON DELETE CASCADE,
    related_topic_id uuid NOT NULL REFERENCES story_topics(id) ON DELETE CASCADE,
    kind text NOT NULL DEFAULT 'related',
    PRIMARY KEY (topic_id, related_topic_id, kind)
);

INSERT INTO story_people (name, aliases)
SELECT v.name, v.aliases
FROM (VALUES
    ('The Quartering', ARRAY['Quartering']::text[]),
    ('PPP', ARRAY['Penny']::text[]),
    ('Warski', ARRAY['Andy Warski']::text[]),
    ('Ethan Klein', ARRAY['H3', 'Ethan']::text[]),
    ('Kim Congdon', ARRAY['Kim']::text[]),
    ('Redbar', ARRAY[]::text[]),
    ('Ben Avery', ARRAY['Avery']::text[]),
    ('ohnepixel', ARRAY['Ohnepixel']::text[])
) AS v(name, aliases)
WHERE NOT EXISTS (SELECT 1 FROM story_people p WHERE lower(p.name) = lower(v.name));

ALTER TABLE wiki_pages DROP CONSTRAINT IF EXISTS wiki_pages_status_check;
ALTER TABLE wiki_pages ADD CONSTRAINT wiki_pages_status_check
    CHECK (status IN ('stub', 'thin', 'real', 'archived', 'draft'));

-- +goose Down
ALTER TABLE wiki_pages DROP CONSTRAINT IF EXISTS wiki_pages_status_check;
ALTER TABLE wiki_pages ADD CONSTRAINT wiki_pages_status_check
    CHECK (status IN ('stub', 'thin', 'real', 'archived'));
DROP TABLE IF EXISTS story_topic_relations;
DROP TABLE IF EXISTS story_topic_people;
DROP TABLE IF EXISTS story_moment_topics;
DROP TABLE IF EXISTS story_moment_people;
DROP TABLE IF EXISTS story_moments;
DROP TABLE IF EXISTS story_topics;
DROP TABLE IF EXISTS story_people;
