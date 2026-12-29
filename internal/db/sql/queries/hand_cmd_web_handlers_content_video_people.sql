-- Queries moved out of cmd/web/handlers/content/video_people.go.
-- The SQL text matches the previous Go statement.

-- source: inline:HandleVideoFaceName
-- name: VideoPeopleHandleVideoFaceName :many
SELECT p.id::text,p.name FROM people p WHERE p.merged_into IS NULL AND NOT p.hidden AND btrim(p.name)<>''
   AND (lower(btrim(p.name))=lower($1) OR EXISTS(SELECT 1 FROM person_aliases a WHERE a.person_id=p.id AND lower(btrim(a.alias))=lower($1))) ORDER BY p.id LIMIT 20;

-- source: inline:HandleVideoFaceName
-- name: VideoPeopleHandleVideoFaceName2 :one
SELECT EXISTS(SELECT 1 FROM face_observations f JOIN face_index_sets s ON s.id=f.set_id JOIN videos v ON v.id=s.video_id WHERE f.person_id=$1 AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)<>$2);
