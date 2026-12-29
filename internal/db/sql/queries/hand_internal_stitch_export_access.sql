-- Queries moved out of internal/stitch/export_access.go.
-- The SQL text matches the previous Go statement.

-- source: inline:ValidateExportJobAccess
-- name: ExportAccessValidateExportJobAccess :one
SELECT created_by,project_id,document_snapshot,segments,global_filters,title,format,quality FROM stitch_jobs WHERE id=$1;

-- source: inline:ValidateExportJobAccess
-- name: ExportAccessValidateExportJobAccess2 :one
SELECT created_by FROM stitch_projects WHERE id=$1;

-- source: inline:ValidateExportJobAccess
-- name: ExportAccessValidateExportJobAccess3 :one
SELECT EXISTS(SELECT 1 FROM stitch_assets WHERE id::text=$1 AND project_id=$2);

-- source: inline:ValidateExportSnapshotJSON
-- name: ExportAccessValidateExportSnapshotJSON :one
SELECT EXISTS(SELECT 1 FROM stitch_assets WHERE id::text=$1 AND project_id=$2);
