-- Queries moved out of internal/stitch/sharing.go.
-- The SQL text matches the previous Go statement.

-- source: inline:sharedSnapshot
-- name: SharingSharedSnapshot :one
SELECT created_by FROM stitch_projects WHERE id=$1;

-- source: inline:sharedSnapshot
-- name: SharingSharedSnapshot2 :one
SELECT title,format,quality,segments,global_filters FROM stitch_projects WHERE id=$1;

-- source: inline:sharedSnapshot
-- name: SharingSharedSnapshot3 :one
SELECT EXISTS(SELECT 1 FROM stitch_assets WHERE id::text=$1 AND project_id=$2);

-- source: inline:CopyShared
-- name: SharingCopyShared :one
INSERT INTO stitch_assets(project_id,owner_id,hash,path,mime,width,height,size) SELECT $1,$2,stitch_assets.hash,stitch_assets.path,stitch_assets.mime,stitch_assets.width,stitch_assets.height,stitch_assets.size FROM stitch_assets WHERE stitch_assets.id::text=$3 AND stitch_assets.project_id=$4 RETURNING id;

-- source: inline:CopyShared
-- name: SharingCopyShared2 :exec
UPDATE stitch_projects SET document=$1,description=$2,tags=$3 WHERE id=$4;
