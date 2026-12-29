-- Queries moved out of internal/vision/face_name.go.
-- The SQL text matches the previous Go statement.

-- source: inline:NameUnassignedFace
-- name: FaceNameNameUnassignedFace :one
SELECT pg_advisory_xact_lock(74823191);

-- source: inline:NameUnassignedFace
-- name: FaceNameNameUnassignedFace2 :one
SELECT f.id FROM face_observations f JOIN face_index_sets s ON s.id=f.set_id WHERE f.id=$1 AND f.person_id IS NULL AND NOT f.dismissed AND f.eligible AND s.active AND s.status='succeeded' FOR UPDATE OF f;

-- source: inline:NameUnassignedFace
-- name: FaceNameNameUnassignedFace3 :one
SELECT pg_advisory_xact_lock(hashtextextended(lower(btrim($1)),0));

-- source: inline:NameUnassignedFace
-- name: FaceNameNameUnassignedFace4 :one
SELECT EXISTS(SELECT 1 FROM people p WHERE p.merged_into IS NULL AND (lower(btrim(p.name))=lower($1) OR EXISTS(SELECT 1 FROM person_aliases a WHERE a.person_id=p.id AND lower(btrim(a.alias))=lower($1))));
