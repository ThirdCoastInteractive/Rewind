-- Queries moved out of internal/stitch/store.go.
-- The SQL text matches the previous Go statement.

-- source: inline:ProjectRevision
-- name: StoreProjectRevision :one
SELECT revision FROM stitch_projects WHERE id=$1 AND created_by=$2;

-- source: inline:DryRun
-- name: StoreDryRun :one
SELECT status,result::text FROM stitch_alignment_jobs WHERE project_id=$1 AND alignment_key=$2;

-- source: inline:Enable
-- name: StoreEnable :one
SELECT editor_enabled, document, revision, title, format, quality, segments, global_filters, description, tags, youtube_chapters, youtube_playlist FROM stitch_projects WHERE id=$1 AND created_by=$2 FOR UPDATE;

-- source: inline:Enable
-- name: StoreEnable2 :exec
UPDATE stitch_projects SET editor_enabled=true, updated_at=now() WHERE id=$1 AND created_by=$2;

-- source: inline:Enable
-- name: StoreEnable3 :exec
UPDATE stitch_projects SET document=$3, legacy_snapshot=COALESCE(legacy_snapshot,$4), document_version=1, editor_enabled=true, revision=0, undo_stack='{}', redo_stack='{}', updated_at=now(), review_status=CASE WHEN review_status='upload' AND upload_ready_revision IS DISTINCT FROM 0 THEN '' ELSE review_status END, review_marked_at=CASE WHEN review_status='upload' AND upload_ready_revision IS DISTINCT FROM 0 THEN NULL ELSE review_marked_at END, review_marked_by=CASE WHEN review_status='upload' AND upload_ready_revision IS DISTINCT FROM 0 THEN NULL ELSE review_marked_by END, upload_ready_at=CASE WHEN review_status='upload' AND upload_ready_revision IS DISTINCT FROM 0 THEN NULL ELSE upload_ready_at END, upload_ready_by=CASE WHEN review_status='upload' AND upload_ready_revision IS DISTINCT FROM 0 THEN NULL ELSE upload_ready_by END, upload_ready_revision=CASE WHEN review_status='upload' AND upload_ready_revision IS DISTINCT FROM 0 THEN NULL ELSE upload_ready_revision END WHERE id=$1 AND created_by=$2;

-- source: inline:Enable
-- name: StoreEnable4 :one
SELECT pg_notify('stitch_projects_changed', $1);

-- source: inline:commit
-- name: StoreCommit :one
SELECT e.id, e.request_hash, e.revision, e.after_document, e.changed_ids, e.summary FROM stitch_edits e JOIN stitch_projects p ON p.id=e.project_id WHERE e.project_id=$1 AND p.created_by=$2 AND e.operation_key=$3;

-- source: inline:commit
-- name: StoreCommit2 :one
SELECT status,result::text FROM stitch_alignment_jobs WHERE project_id=$1 AND alignment_key=$2;

-- source: inline:commit
-- name: StoreCommit3 :exec
INSERT INTO stitch_alignment_jobs(project_id,owner_id,caption_id,language,model_version,source_video_id,source_start_us,source_end_us,start_us,end_us,text,alignment_key,status) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,'pending');

-- source: inline:commit
-- name: StoreCommit4 :one
SELECT pg_notify('stitch_alignment_jobs_changed',$1);

-- source: inline:commit
-- name: StoreCommit5 :exec
UPDATE stitch_alignment_jobs SET status='pending',result='{}'::jsonb,error='',locked_by='',updated_at=now() WHERE project_id=$1 AND alignment_key=$2 AND status='error';

-- source: inline:commit
-- name: StoreCommit6 :one
SELECT pg_notify('stitch_alignment_jobs_changed',$1);

-- source: inline:commit
-- name: StoreCommit7 :one
INSERT INTO stitch_edits(project_id,owner_id,operation_key,request_hash,revision,actor_kind,actor_id,actor_name,summary,kind,before_document,after_document,changed_ids,operations) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14) RETURNING id;

-- source: inline:commit
-- name: StoreCommit8 :exec
UPDATE stitch_projects SET document=$3, revision=$4, undo_stack=array_append(undo_stack,$5), redo_stack='{}', title=$6, updated_at=now(), review_status=CASE WHEN review_status='upload' AND $4 IS DISTINCT FROM upload_ready_revision THEN '' ELSE review_status END, review_marked_at=CASE WHEN review_status='upload' AND $4 IS DISTINCT FROM upload_ready_revision THEN NULL ELSE review_marked_at END, review_marked_by=CASE WHEN review_status='upload' AND $4 IS DISTINCT FROM upload_ready_revision THEN NULL ELSE review_marked_by END, upload_ready_at=CASE WHEN review_status='upload' AND $4 IS DISTINCT FROM upload_ready_revision THEN NULL ELSE upload_ready_at END, upload_ready_by=CASE WHEN review_status='upload' AND $4 IS DISTINCT FROM upload_ready_revision THEN NULL ELSE upload_ready_by END, upload_ready_revision=CASE WHEN review_status='upload' AND $4 IS DISTINCT FROM upload_ready_revision THEN NULL ELSE upload_ready_revision END WHERE id=$1 AND created_by=$2;

-- source: inline:commit
-- name: StoreCommit9 :one
SELECT pg_notify('stitch_projects_changed',$1);

-- source: inline:resolveDiscardClipSegments
-- name: StoreResolveDiscardClipSegments :one
SELECT id FROM clips WHERE id=$1 FOR UPDATE;

-- source: inline:History
-- name: StoreHistory :one
SELECT EXISTS(SELECT 1 FROM stitch_projects WHERE id=$1 AND created_by=$2);

-- source: inline:History
-- name: StoreHistory2 :many
SELECT e.id,e.revision,e.actor_kind,e.actor_id,e.actor_name,e.summary,e.kind,e.changed_ids,e.operations,e.created_at FROM stitch_edits e WHERE e.project_id=$1 AND e.revision>$2 ORDER BY e.revision LIMIT $3;

-- source: inline:historyMove
-- name: StoreHistoryMove :one
SELECT e.id,e.request_hash,e.revision,e.after_document,e.changed_ids FROM stitch_edits e JOIN stitch_projects p ON p.id=e.project_id WHERE e.project_id=$1 AND p.created_by=$2 AND e.operation_key=$3;

-- source: inline:historyMove
-- name: StoreHistoryMove2 :one
SELECT before_document,after_document,changed_ids FROM stitch_edits WHERE id=$1 AND project_id=$2;

-- source: inline:historyMove
-- name: StoreHistoryMove3 :one
INSERT INTO stitch_edits(project_id,owner_id,operation_key,request_hash,revision,actor_kind,actor_id,actor_name,summary,kind,before_document,after_document,changed_ids,operations) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14) RETURNING id;

-- source: inline:historyMove
-- name: StoreHistoryMove4 :exec
UPDATE stitch_projects SET document=$3,revision=$4,undo_stack=$5,redo_stack=$6,title=COALESCE($3::jsonb->>'title',''),updated_at=now(), review_status=CASE WHEN review_status='upload' AND $4 IS DISTINCT FROM upload_ready_revision THEN '' ELSE review_status END, review_marked_at=CASE WHEN review_status='upload' AND $4 IS DISTINCT FROM upload_ready_revision THEN NULL ELSE review_marked_at END, review_marked_by=CASE WHEN review_status='upload' AND $4 IS DISTINCT FROM upload_ready_revision THEN NULL ELSE review_marked_by END, upload_ready_at=CASE WHEN review_status='upload' AND $4 IS DISTINCT FROM upload_ready_revision THEN NULL ELSE upload_ready_at END, upload_ready_by=CASE WHEN review_status='upload' AND $4 IS DISTINCT FROM upload_ready_revision THEN NULL ELSE upload_ready_by END, upload_ready_revision=CASE WHEN review_status='upload' AND $4 IS DISTINCT FROM upload_ready_revision THEN NULL ELSE upload_ready_revision END WHERE id=$1 AND created_by=$2;

-- source: inline:historyMove
-- name: StoreHistoryMove5 :one
SELECT pg_notify('stitch_projects_changed',$1);
