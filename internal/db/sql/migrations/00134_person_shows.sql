-- +goose Up
-- people.creator_id stays the optional home creator, not a show membership.
-- Keep index people_creator_id_uidx: it only stops two people from claiming
-- the same home creator. Two hosts of one show are two people, linked below.
-- A wiki page pointed at a show creator is not that home creator.

ALTER TABLE people
    ADD COLUMN aliases TEXT[] NOT NULL DEFAULT '{}',
    ADD COLUMN wiki_slug TEXT NULL,
    ADD COLUMN wiki_tree TEXT NULL DEFAULT 'creator';

ALTER TABLE people
    ADD CONSTRAINT people_wiki_tree_chk CHECK (wiki_tree IS NULL OR wiki_tree = 'creator');

CREATE TABLE person_shows (
    person_id UUID NOT NULL REFERENCES people(id) ON DELETE CASCADE,
    show_creator_id UUID NOT NULL REFERENCES creators(id) ON DELETE CASCADE,
    role TEXT NOT NULL CHECK (role IN ('host', 'co-host', 'guest', 'subject')),
    starts_on DATE NULL,
    ends_on DATE NULL,
    PRIMARY KEY (person_id, show_creator_id, role)
);

CREATE INDEX person_shows_show_idx ON person_shows (show_creator_id);

INSERT INTO person_shows (person_id, show_creator_id, role)
SELECT person_id,
       creator_id,
       CASE role WHEN 'host' THEN 'host' ELSE 'guest' END
FROM creator_hosts;

DROP TABLE creator_hosts;

ALTER TABLE wiki_pages
    ADD COLUMN person_id UUID NULL REFERENCES people(id) ON DELETE SET NULL;

CREATE INDEX wiki_pages_person_idx ON wiki_pages (person_id) WHERE person_id IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS wiki_pages_person_idx;
ALTER TABLE wiki_pages DROP COLUMN IF EXISTS person_id;

CREATE TABLE creator_hosts (
    creator_id UUID NOT NULL REFERENCES creators(id) ON DELETE CASCADE,
    person_id UUID NOT NULL REFERENCES people(id) ON DELETE CASCADE,
    role TEXT NOT NULL CHECK (role IN ('host', 'regular')),
    PRIMARY KEY (creator_id, person_id)
);

INSERT INTO creator_hosts (creator_id, person_id, role)
SELECT show_creator_id,
       person_id,
       CASE WHEN bool_or(role = 'host') THEN 'host' ELSE 'regular' END
FROM person_shows
GROUP BY show_creator_id, person_id;

DROP TABLE person_shows;

ALTER TABLE people DROP CONSTRAINT IF EXISTS people_wiki_tree_chk;
ALTER TABLE people DROP COLUMN IF EXISTS wiki_tree;
ALTER TABLE people DROP COLUMN IF EXISTS wiki_slug;
ALTER TABLE people DROP COLUMN IF EXISTS aliases;
