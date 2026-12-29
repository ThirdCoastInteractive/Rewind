-- Queries moved out of cmd/web/handlers/content/people.go.
-- The SQL text matches the previous Go statement.

-- source: inline:listFacePickerPeople
-- name: PeopleListFacePickerPeople :many
SELECT id::text, name
		FROM people
		WHERE merged_into IS NULL
		  AND NOT hidden
		  AND btrim(name) <> ''
		  AND ($1 = '' OR name ILIKE '%' || $1 || '%' OR EXISTS (
			SELECT 1 FROM person_aliases pa
			WHERE pa.person_id = people.id AND pa.alias ILIKE '%' || $1 || '%'))
		ORDER BY lower(name), id
		LIMIT $2;

-- source: inline:listUnassignedFaceReview
-- name: PeopleListUnassignedFaceReview :many
SELECT f.id, s.video_id, COALESCE(v.title, ''), f.sample_ts, f.score, f.frame_ref,
		       s.id, COALESCE(s.asset_fingerprint, ''), f.sample_index, f.face_index
		FROM face_observations f
		JOIN face_index_sets s ON s.id=f.set_id AND s.active
		JOIN videos v ON v.id=s.video_id
		WHERE f.eligible AND NOT f.dismissed
		  AND (($3::uuid IS NULL AND f.person_id IS NULL AND f.assignment='unassigned') OR ($3::uuid IS NOT NULL AND f.person_id=$3))
		  AND v.deleted_at IS NULL
		  AND COALESCE(v.tenant_id, '00000000-0000-0000-0000-000000000000'::uuid)=$1
		ORDER BY s.updated_at DESC, f.sample_ts, f.id
		LIMIT 25 OFFSET $2;
