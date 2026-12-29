-- Queries moved out of internal/stitch/render_snapshot.go.
-- The SQL text matches the previous Go statement.

-- source: inline:BuildRenderSnapshotWithAssets
-- name: RenderSnapshotBuildRenderSnapshotWithAssets :one
SELECT id,hash,path,mime,width,height,size FROM stitch_assets WHERE id=$1 AND project_id=$2 AND owner_id=$3;
