-- Queries moved out of internal/stitch/media_store.go.
-- The SQL text matches the previous Go statement.

-- source: inline:AddAsset
-- name: MediaStoreAddAsset :one
SELECT id FROM stitch_projects WHERE id=$1 AND created_by=$2 FOR UPDATE;

-- source: inline:AddAsset
-- name: MediaStoreAddAsset2 :one
INSERT INTO stitch_assets(project_id,owner_id,hash,path,mime,width,height,size) SELECT $1,$2,$3,$4,$5,$6,$7,$8 WHERE EXISTS (SELECT 1 FROM stitch_projects WHERE id=$1 AND created_by=$2) ON CONFLICT(project_id,hash) DO UPDATE SET hash=EXCLUDED.hash RETURNING id,project_id,hash,path,mime,width,height,size;

-- source: inline:GetAsset
-- name: MediaStoreGetAsset :one
SELECT a.id,a.project_id,a.hash,a.path,a.mime,a.width,a.height,a.size,CASE WHEN EXISTS(SELECT 1 FROM stitch_thumbnail_renders r WHERE r.asset_id=a.id) THEN 'thumbnail' ELSE 'image' END FROM stitch_assets a JOIN stitch_projects p ON p.id=a.project_id WHERE a.id=$1 AND a.project_id=$2 AND a.owner_id=$3 AND p.created_by=$3;
