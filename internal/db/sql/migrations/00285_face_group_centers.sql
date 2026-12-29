-- +goose Up
-- Cache only the mean of the complete assigned population. Reconciliation
-- still checks all active evidence, eligibility, scope and corrections live.
CREATE TABLE face_group_centers (
    person_id uuid PRIMARY KEY REFERENCES people(id) ON DELETE CASCADE,
    changed_xid bigint NOT NULL DEFAULT txid_current(),
    sample_count integer,
    center vector(512)
);
ALTER TABLE face_group_centers ALTER COLUMN center SET STORAGE PLAIN;
CREATE INDEX face_group_centers_pending ON face_group_centers(person_id) WHERE sample_count IS NULL;

-- Keep invalidation in the same transaction as assignment and vector edits.
-- A bulk merge need only dirty each person once per transaction.
-- +goose StatementBegin
CREATE FUNCTION invalidate_face_group_center() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    previous_id uuid;
    current_id uuid;
BEGIN
    IF TG_OP <> 'INSERT' THEN previous_id := OLD.person_id; END IF;
    IF TG_OP <> 'DELETE' THEN current_id := NEW.person_id; END IF;
    IF previous_id IS NULL AND current_id IS NULL THEN RETURN NULL; END IF;
    INSERT INTO face_group_centers AS c(person_id)
    SELECT DISTINCT id FROM unnest(ARRAY[previous_id,current_id]) AS affected(id)
    WHERE id IS NOT NULL ORDER BY id
    ON CONFLICT (person_id) DO UPDATE SET changed_xid=excluded.changed_xid,
        sample_count=NULL, center=NULL
    WHERE c.changed_xid<>excluded.changed_xid OR c.sample_count IS NOT NULL;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER face_group_center_change
    AFTER INSERT OR DELETE OR UPDATE OF person_id, embedding ON face_observations
    FOR EACH ROW EXECUTE FUNCTION invalidate_face_group_center();

INSERT INTO face_group_centers(person_id)
SELECT DISTINCT person_id FROM face_observations WHERE person_id IS NOT NULL;

-- Compute outside the merge lock. The version comparison prevents a stale
-- refresh from replacing a concurrent invalidation. Missing centers always
-- fall back to avg() over the exact active subset.
-- +goose StatementBegin
CREATE FUNCTION refresh_face_group_centers(batch_size integer) RETURNS integer
LANGUAGE sql AS $$
    WITH pending AS MATERIALIZED (
        SELECT person_id,changed_xid FROM face_group_centers
        WHERE sample_count IS NULL ORDER BY person_id LIMIT batch_size
    ), measured AS MATERIALIZED (
        SELECT p.person_id,p.changed_xid,n.total,
            CASE WHEN n.total BETWEEN 3 AND 2000 THEN
                (SELECT avg(f.embedding) FROM face_observations f WHERE f.person_id=p.person_id)
            END AS center
        FROM pending p CROSS JOIN LATERAL (
            SELECT count(*)::integer AS total FROM (
                SELECT 1 FROM face_observations f WHERE f.person_id=p.person_id LIMIT 2001
            ) evidence
        ) n
    ), available AS MATERIALIZED (
        -- Never wait behind a merge or a human correction. Skip any rows
        -- locked since the batch started and retry in the next sweep.
        SELECT m.* FROM measured m JOIN face_group_centers c USING (person_id)
        WHERE c.changed_xid=m.changed_xid AND c.sample_count IS NULL
        ORDER BY m.person_id FOR UPDATE OF c SKIP LOCKED
    ), saved AS (
        UPDATE face_group_centers c SET sample_count=m.total,center=m.center
        FROM available m WHERE c.person_id=m.person_id AND c.changed_xid=m.changed_xid
          AND c.sample_count IS NULL
        RETURNING c.person_id
    )
    SELECT count(*)::integer FROM saved
$$;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER face_group_center_change ON face_observations;
DROP FUNCTION invalidate_face_group_center();
DROP FUNCTION refresh_face_group_centers(integer);
DROP TABLE face_group_centers;
