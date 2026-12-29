-- Queries moved out of internal/mcp/teaser.go.
-- The SQL text matches the previous Go statement.

-- source: inline:scopeOnlyTeasers
-- name: TeaserScopeOnlyTeasers :many
SELECT vt.video_id,v.title,v.uploader,v.media,v.duration_seconds,vt.lang::text,vt.cues FROM video_transcripts vt JOIN videos v ON v.id=vt.video_id LEFT JOIN channels ch ON ch.id=v.channel_row_id WHERE v.deleted_at IS NULL AND ($1::uuid IS NULL OR v.id=$1) AND ($2::uuid IS NULL OR ch.id=$2) AND ($3::uuid IS NULL OR EXISTS(SELECT 1 FROM effective_video_shows evs WHERE evs.video_id=v.id AND evs.show_creator_id=$3)) AND ($6::uuid IS NULL OR v.tenant_id=$6) ORDER BY vt.video_id,vt.lang::text LIMIT $4 OFFSET $5;

-- source: inline:checkTeaser
-- name: TeaserCheckTeaser :many
SELECT id, media, duration_seconds, video_path FROM videos WHERE id=ANY($1::uuid[]);

-- source: inline:checkTeaser
-- name: TeaserCheckTeaser2 :one
SELECT censor_result FROM stitch_jobs WHERE project_id=$1 AND project_revision=$2 AND render_kind='export' AND status='ready' ORDER BY finished_at DESC LIMIT 1;
