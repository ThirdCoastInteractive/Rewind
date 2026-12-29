-- +goose Up
-- Group reconciliation and manual merges repeatedly look up all evidence for
-- one person. The embedding index does not support these identity lookups.
CREATE INDEX face_observations_person_lookup ON face_observations(person_id) WHERE person_id IS NOT NULL;
CREATE INDEX face_corrections_person_lookup ON face_corrections(person_id) WHERE person_id IS NOT NULL;

-- +goose Down
DROP INDEX face_corrections_person_lookup;
DROP INDEX face_observations_person_lookup;
