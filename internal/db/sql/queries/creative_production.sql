-- name: CreativeProjects :many
SELECT DISTINCT ON (project_id) overview, created_at
FROM creative_revisions WHERE owner_id=$1 AND tenant_id=$2
ORDER BY project_id, revision DESC;

-- name: CreativeBrandingProjects :many
-- Keep linked items in the same snapshot as their card. Page by project to
-- avoid holding the full production history in memory for one search.
SELECT DISTINCT ON (project_id) project_id, document
FROM creative_revisions
WHERE owner_id=$1 AND tenant_id=$2 AND project_id > $3
ORDER BY project_id, revision DESC LIMIT 16;

-- name: CreativeRetryIngest :execrows
UPDATE ingest_jobs i
SET status='queued', attempts=0, started_at=NULL, finished_at=NULL,
    last_error=NULL, updated_at=NOW()
FROM download_jobs d
WHERE i.id=$1 AND i.status='failed' AND d.id=i.download_job_id
  AND d.archived_by=$2 AND d.url LIKE 'upload://creative/%'
  AND NOT EXISTS (SELECT 1 FROM ingest_jobs active
                  WHERE active.download_job_id=d.id AND active.status IN ('queued','processing'));

-- name: CreativeRead :one
SELECT document,request_hash FROM creative_revisions
WHERE owner_id=$1 AND tenant_id=$2 AND project_id=$3
AND ($4::bigint=0 OR revision=$4)
AND ($5::text='' OR operation_key=$5)
ORDER BY revision DESC LIMIT 1;

-- name: CreativeHistory :many
SELECT revision,actor,summary,created_at FROM creative_revisions
WHERE owner_id=$1 AND tenant_id=$2 AND project_id=$3
AND ($4::bigint=0 OR revision < $4)
ORDER BY revision DESC LIMIT 100;

-- name: CreativeAppend :exec
INSERT INTO creative_revisions (owner_id,tenant_id,project_id,revision,operation_key,request_hash,actor,summary,document,overview)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10);

-- name: CreativeLinkTimeline :exec
INSERT INTO creative_timelines(owner_id,tenant_id,project_id,revision,stitch_id,origin)
SELECT $1,$2,$3,$4,p.id,$6 FROM stitch_projects p
WHERE p.id=$5 AND p.created_by=$1
ON CONFLICT DO NOTHING;

-- name: CreativeTimelines :many
SELECT t.revision,t.stitch_id,t.origin,p.title,t.created_at
FROM creative_timelines t JOIN stitch_projects p ON p.id=t.stitch_id AND p.created_by=t.owner_id
WHERE t.owner_id=$1 AND t.tenant_id=$2 AND t.project_id=$3
ORDER BY t.created_at DESC LIMIT 100;

-- name: CreativeCreatorEpisodes :many
-- One preferred transcript per episode. Explicit show membership takes
-- precedence over the channel fallback in effective_video_shows.
SELECT v.id AS video_id, v.title, v.upload_date, t.cues
FROM videos v
CROSS JOIN LATERAL (
    SELECT vt.cues FROM video_transcripts vt
    WHERE vt.video_id = v.id AND vt.lang::text NOT LIKE '%-x-ytauto'
      AND jsonb_typeof(vt.cues) = 'array' AND vt.cues <> '[]'::jsonb
    ORDER BY CASE WHEN vt.lang::text = 'en' THEN 0 ELSE 1 END, vt.lang
    LIMIT 1
) t
WHERE v.tenant_id = sqlc.arg(tenant_id) AND v.deleted_at IS NULL
  AND EXISTS (SELECT 1 FROM effective_video_shows evs
              WHERE evs.video_id = v.id AND evs.show_creator_id = sqlc.arg(creator_id))
ORDER BY v.upload_date DESC NULLS LAST, v.id DESC
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);
