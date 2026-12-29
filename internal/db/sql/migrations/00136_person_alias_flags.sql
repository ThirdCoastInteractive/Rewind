-- +goose Up
-- person_aliases is the source of truth for the offensive flag.
-- people.aliases stays the list of alias strings, including offensive ones.

CREATE TABLE person_aliases (
    person_id UUID NOT NULL REFERENCES people(id) ON DELETE CASCADE,
    alias TEXT NOT NULL,
    offensive BOOLEAN NOT NULL DEFAULT false,
    PRIMARY KEY (person_id, alias)
);

CREATE UNIQUE INDEX person_aliases_person_lower_alias_uidx
    ON person_aliases (person_id, lower(alias));

INSERT INTO person_aliases (person_id, alias, offensive)
SELECT id, alias, false
FROM (
    SELECT DISTINCT ON (p.id, lower(btrim(a)))
           p.id,
           btrim(a) AS alias
    FROM people p
    CROSS JOIN LATERAL unnest(p.aliases) AS a
    WHERE btrim(a) <> ''
    ORDER BY p.id, lower(btrim(a)), btrim(a)
) AS copied;

-- +goose Down
DROP TABLE person_aliases;
