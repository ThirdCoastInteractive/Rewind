-- Queries moved out of internal/stitch/store_sources.go.
-- The SQL text matches the previous Go statement.

-- source: inline:validateNestedRenderJob
-- name: StoreSourcesValidateNestedRenderJob :one
SELECT created_by::text,document_snapshot,segments FROM stitch_jobs WHERE id=$1;

-- source: inline:nestedVideoInWorkspace
-- name: StoreSourcesNestedVideoInWorkspace :one
SELECT EXISTS(SELECT 1 FROM videos WHERE id=$1 AND tenant_id=$2);

-- source: inline:nestedVideoInWorkspace
-- name: StoreSourcesNestedVideoInWorkspace2 :one
SELECT EXISTS(SELECT 1 FROM videos WHERE id=$1 AND tenant_id=$2);

-- source: inline:nestedClipInWorkspace
-- name: StoreSourcesNestedClipInWorkspace :one
SELECT EXISTS(SELECT 1 FROM clips c JOIN videos v ON v.id=c.video_id WHERE c.id=$1 AND v.tenant_id=$2);

-- source: inline:nestedClipInWorkspace
-- name: StoreSourcesNestedClipInWorkspace2 :one
SELECT EXISTS(SELECT 1 FROM clips c JOIN videos v ON v.id=c.video_id WHERE c.id=$1 AND v.tenant_id=$2);

-- source: inline:validateSourcesWithExistingExports
-- name: StoreSourcesValidateSourcesWithExistingExports :one
SELECT pg_advisory_xact_lock(hashtextextended('stitch-export:' || $1::uuid::text, 0));

-- source: inline:validateSourcesWithExistingExports
-- name: StoreSourcesValidateSourcesWithExistingExports2 :one
SELECT duration_seconds FROM videos WHERE id=$1 AND tenant_id=$2;

-- source: inline:validateSourcesWithExistingExports
-- name: StoreSourcesValidateSourcesWithExistingExports3 :one
SELECT created_by::text,superseded_at IS NOT NULL,file_deleted_at IS NOT NULL FROM stitch_jobs WHERE id=$1;
