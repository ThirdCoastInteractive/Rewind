-- +goose NO TRANSACTION
-- +goose Up
-- Enumerate a video's distinct identities without touching vectors or
-- building a bitmap of all assigned observations in the library.
CREATE INDEX CONCURRENTLY IF NOT EXISTS face_assigned_set_person_idx
    ON face_observations(set_id, person_id) WHERE person_id IS NOT NULL;

-- Count and validate evidence before reading the 512-dimensional vectors.
CREATE INDEX CONCURRENTLY IF NOT EXISTS face_person_evidence_idx
    ON face_observations(person_id, set_id) INCLUDE (sample_ts, eligible)
    WHERE person_id IS NOT NULL;

-- Even one historical manual or dismissed observation blocks a merge.
CREATE INDEX CONCURRENTLY IF NOT EXISTS face_person_protected_idx
    ON face_observations(person_id)
    WHERE person_id IS NOT NULL AND (assignment <> 'automatic' OR dismissed);

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS face_person_protected_idx;
DROP INDEX CONCURRENTLY IF EXISTS face_person_evidence_idx;
DROP INDEX CONCURRENTLY IF EXISTS face_assigned_set_person_idx;
