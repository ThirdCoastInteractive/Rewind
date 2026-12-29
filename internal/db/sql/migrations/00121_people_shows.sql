-- +goose Up
CREATE UNIQUE INDEX people_creator_id_uidx ON people (creator_id) WHERE creator_id IS NOT NULL;

CREATE TABLE creator_hosts (
    creator_id UUID NOT NULL REFERENCES creators(id) ON DELETE CASCADE,
    person_id  UUID NOT NULL REFERENCES people(id) ON DELETE CASCADE,
    role       TEXT NOT NULL CHECK (role IN ('host', 'regular')),
    PRIMARY KEY (creator_id, person_id)
);

ALTER TABLE videos ADD COLUMN show_creator_id UUID REFERENCES creators(id) ON DELETE SET NULL;
CREATE INDEX videos_show_creator_idx ON videos (show_creator_id) WHERE show_creator_id IS NOT NULL;

ALTER TABLE video_speaker_identities ADD COLUMN person_id UUID REFERENCES people(id) ON DELETE SET NULL;
CREATE INDEX video_speaker_identities_person_idx ON video_speaker_identities (person_id) WHERE person_id IS NOT NULL;

ALTER TABLE voice_profiles ADD COLUMN person_id UUID REFERENCES people(id) ON DELETE SET NULL;
ALTER TABLE voice_profiles ALTER COLUMN creator_id DROP NOT NULL;
ALTER TABLE voice_profiles DROP CONSTRAINT IF EXISTS voice_profiles_tenant_id_creator_id_key;
ALTER TABLE voice_profiles DROP CONSTRAINT IF EXISTS voice_profiles_tenant_id_creator_id_key;
CREATE UNIQUE INDEX voice_profiles_tenant_person_uidx ON voice_profiles (tenant_id, person_id) WHERE person_id IS NOT NULL;

UPDATE voice_profiles AS vp
SET person_id = singleton.person_id
FROM (
    SELECT creator_id, (array_agg(id))[1] AS person_id
    FROM people
    WHERE creator_id IS NOT NULL
    GROUP BY creator_id
    HAVING COUNT(*) = 1
) AS singleton
WHERE vp.creator_id = singleton.creator_id;

UPDATE video_speaker_identities AS vsi
SET person_id = singleton.person_id
FROM (
    SELECT creator_id, (array_agg(id))[1] AS person_id
    FROM people
    WHERE creator_id IS NOT NULL
    GROUP BY creator_id
    HAVING COUNT(*) = 1
) AS singleton
WHERE vsi.creator_id = singleton.creator_id;

UPDATE voice_profiles
SET enabled = false
WHERE person_id IS NULL;

-- +goose Down
DROP INDEX IF EXISTS voice_profiles_tenant_person_uidx;
ALTER TABLE voice_profiles DROP COLUMN IF EXISTS person_id;
CREATE UNIQUE INDEX voice_profiles_tenant_id_creator_id_key ON voice_profiles (tenant_id, creator_id) WHERE creator_id IS NOT NULL;
DROP INDEX IF EXISTS video_speaker_identities_person_idx;
ALTER TABLE video_speaker_identities DROP COLUMN IF EXISTS person_id;
DROP INDEX IF EXISTS videos_show_creator_idx;
ALTER TABLE videos DROP COLUMN IF EXISTS show_creator_id;
DROP TABLE IF EXISTS creator_hosts;
DROP INDEX IF EXISTS people_creator_id_uidx;
