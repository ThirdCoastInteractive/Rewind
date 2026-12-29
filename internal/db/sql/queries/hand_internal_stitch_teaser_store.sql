-- Queries moved out of internal/stitch/teaser_store.go.
-- The SQL text matches the previous Go statement.

-- source: inline:CreateTeaser
-- name: TeaserStoreCreateTeaser :one
SELECT pg_advisory_xact_lock(hashtextextended($1,0));

-- source: inline:CreateTeaser
-- name: TeaserStoreCreateTeaser2 :one
SELECT created_by, document, revision FROM stitch_projects WHERE id=$1 FOR UPDATE;

-- source: inline:CreateTeaser
-- name: TeaserStoreCreateTeaser3 :one
SELECT id,request_hash,revision,after_document FROM stitch_edits WHERE project_id=$1 AND operation_key=$2;

-- source: inline:CreateTeaser
-- name: TeaserStoreCreateTeaser4 :exec
INSERT INTO stitch_projects (id,created_by,title,format,quality,segments,global_filters,document,document_version,revision,editor_enabled,undo_stack,redo_stack) VALUES ($1,$2,$3,'mp4','high','[]','[]',$4,1,1,true,'{}','{}');

-- source: inline:CreateTeaser
-- name: TeaserStoreCreateTeaser5 :one
INSERT INTO stitch_edits (project_id,owner_id,operation_key,request_hash,revision,actor_kind,actor_id,actor_name,summary,kind,before_document,after_document,changed_ids,operations) VALUES ($1,$2,$3,$4,1,$5,$6,$7,$8,'create',$9,$10,'[]','[]') RETURNING id;

-- source: inline:CreateTeaser
-- name: TeaserStoreCreateTeaser6 :exec
UPDATE stitch_projects SET undo_stack=array_append(undo_stack,$2), updated_at=now() WHERE id=$1;

-- source: inline:validateTeaserSources
-- name: TeaserStoreValidateTeaserSources :one
SELECT duration_seconds FROM videos WHERE id=$1;
