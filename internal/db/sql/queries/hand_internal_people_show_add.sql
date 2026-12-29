-- Queries moved out of internal/people/show_add.go.
-- The SQL text matches the previous Go statement.

-- source: inline:AddShow
-- name: ShowAddAddShow :one
SELECT id FROM people WHERE id=$1 AND NOT hidden AND merged_into IS NULL FOR SHARE;

-- source: inline:AddShow
-- name: ShowAddAddShow2 :one
SELECT pg_advisory_xact_lock(hashtextextended('person-show:'||lower($1),0));

-- source: inline:AddShow
-- name: ShowAddAddShow3 :many
SELECT id FROM creators WHERE lower(btrim(regexp_replace(name,'\s+',' ','g')))=lower($1) ORDER BY id LIMIT 2;

-- source: inline:AddShow
-- name: ShowAddAddShow4 :exec
INSERT INTO creators(id,name) VALUES($1,$2);

-- source: inline:AddShow
-- name: ShowAddAddShow5 :one
SELECT EXISTS(SELECT 1 FROM people WHERE creator_id=$1);

-- source: inline:AddShow
-- name: ShowAddAddShow6 :execrows
INSERT INTO person_shows(person_id,show_creator_id,role) SELECT $1,c.id,$3 FROM creators c WHERE c.id=$2 ON CONFLICT(person_id,show_creator_id,role) DO NOTHING;

-- source: inline:AddShow
-- name: ShowAddAddShow7 :one
SELECT EXISTS(SELECT 1 FROM creators WHERE id=$1);
