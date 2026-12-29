-- Queries moved out of internal/voicecampaign/service.go.
-- The SQL text matches the previous Go statement.

-- source: statusQuery
-- name: Status :many
WITH chosen AS (SELECT c.* FROM voice_campaigns c WHERE EXISTS(SELECT 1 FROM users actor WHERE actor.id=$1 AND actor.enabled AND actor.deleted_at IS NULL AND (c.user_id=actor.id OR (actor.role='admin' AND c.tenant_scoped=$4 AND c.tenant_id=$5))) AND ($2::uuid IS NULL OR c.id=$2) AND ($3::uuid IS NULL OR c.show_id=$3) AND (NOT $4 OR (c.tenant_scoped AND c.tenant_id=$5)) ORDER BY c.created_at DESC LIMIT 20)
SELECT c.id::text,c.show_id::text,cr.name,COALESCE(c.person_id::text,''),c.state,c.auto_new,c.max_videos,c.last_error,
 count(t.id)::int,count(t.id) FILTER(WHERE t.state='pending')::int,count(t.id) FILTER(WHERE t.state='running')::int,count(t.id) FILTER(WHERE t.state='completed')::int,count(t.id) FILTER(WHERE t.state='failed')::int,count(t.id) FILTER(WHERE t.state='cancelled')::int,COALESCE(max(v.title) FILTER(WHERE t.state='running'),'')
FROM chosen c JOIN creators cr ON cr.id=c.show_id LEFT JOIN voice_campaign_targets t ON t.campaign_id=c.id LEFT JOIN videos v ON v.id=t.video_id
GROUP BY c.id,c.show_id,cr.name,c.person_id,c.state,c.auto_new,c.max_videos,c.last_error,c.created_at ORDER BY c.created_at DESC;

-- source: inline:validate
-- name: ServiceValidate :one
SELECT EXISTS(SELECT 1 FROM creators c WHERE c.id=$1 AND EXISTS(SELECT 1 FROM users u WHERE u.id=$3 AND u.enabled AND u.deleted_at IS NULL) AND ($2::uuid IS NULL OR EXISTS(SELECT 1 FROM people p JOIN person_shows ps ON ps.person_id=p.id WHERE p.id=$2 AND ps.show_creator_id=c.id AND NOT p.hidden AND p.merged_into IS NULL)));

-- source: inline:Start
-- name: ServiceStart :one
SELECT id FROM voice_campaigns WHERE user_id=$1 AND show_id=$2 AND person_id IS NOT DISTINCT FROM $3 AND tenant_id=$4 AND tenant_scoped=$5 AND state IN ('active','paused') FOR UPDATE;

-- source: inline:Start
-- name: ServiceStart2 :one
SELECT count(*) FROM voice_campaigns WHERE user_id=$1 AND state IN ('active','paused');

-- source: inline:Start
-- name: ServiceStart3 :one
INSERT INTO voice_campaigns(user_id,tenant_id,tenant_scoped,show_id,person_id,auto_new,max_videos) VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING id;

-- source: inline:Start
-- name: ServiceStart4 :exec
UPDATE voice_campaigns SET enabled_at=CASE WHEN NOT auto_new AND $2 THEN now() ELSE enabled_at END,auto_new=auto_new OR $2,updated_at=now() WHERE id=$1;

-- source: inline:control
-- name: ServiceControl :execrows
UPDATE voice_campaigns c SET state=$3,auto_new=CASE WHEN $3='cancelled' THEN false ELSE auto_new END,updated_at=now() WHERE c.id=$1 AND EXISTS(SELECT 1 FROM users actor WHERE actor.id=$2 AND actor.enabled AND actor.deleted_at IS NULL AND (c.user_id=actor.id OR (actor.role='admin' AND c.tenant_scoped=$4 AND c.tenant_id=$5))) AND (NOT $4 OR (c.tenant_scoped AND c.tenant_id=$5)) AND c.state IN ('active','paused');

-- source: inline:control
-- name: ServiceControl2 :exec
UPDATE ml_jobs j SET status=$2,lease_token=gen_random_uuid(),locked_at=NULL,locked_by='',last_error=CASE WHEN $2='paused' THEN 'voice campaign paused' ELSE 'cancelled' END,updated_at=now() FROM voice_campaign_targets t WHERE t.campaign_id=$1 AND j.id=t.stage_job_id AND j.voice_campaign_target_id=t.id AND j.status IN ('queued','processing','waiting_model','waiting_assets','retry_wait','paused') AND (t.stage_created OR j.locked_by LIKE 'voice-campaign-%');

-- source: inline:control
-- name: ServiceControl3 :exec
UPDATE ml_jobs j SET voice_campaign_target_id=NULL FROM voice_campaign_targets t WHERE t.campaign_id=$1 AND j.voice_campaign_target_id=t.id AND (NOT t.stage_created OR $2='cancelled');

-- source: inline:control
-- name: ServiceControl4 :exec
UPDATE voice_campaign_targets SET state=$2,lease_token=gen_random_uuid(),updated_at=now() WHERE campaign_id=$1 AND state IN ('pending','running');

-- source: inline:Refresh
-- name: ServiceRefresh :exec
INSERT INTO voice_campaign_targets(campaign_id,video_id,origin)
 SELECT c.id,v.id,'new' FROM (SELECT c.* FROM voice_campaigns c JOIN users u ON u.id=c.user_id AND u.enabled AND u.deleted_at IS NULL WHERE c.state='active' AND c.auto_new ORDER BY c.updated_at LIMIT 50) c
 CROSS JOIN LATERAL (SELECT v.id FROM videos v
 WHERE v.created_at>=c.enabled_at AND EXISTS(SELECT 1 FROM effective_video_shows evs WHERE evs.video_id=v.id AND evs.show_creator_id=c.show_id) AND (NOT c.tenant_scoped OR v.tenant_id=c.tenant_id) AND NULLIF(btrim(v.video_path),'') IS NOT NULL
 AND NOT EXISTS(SELECT 1 FROM voice_campaign_targets old WHERE old.campaign_id=c.id AND old.video_id=v.id)
 ORDER BY v.created_at,v.id LIMIT GREATEST(0,20-(SELECT count(*)::int FROM voice_campaign_targets pending WHERE pending.campaign_id=c.id AND pending.state IN ('pending','running')))) v ON CONFLICT(campaign_id,video_id) DO NOTHING;

-- source: inline:Refresh
-- name: ServiceRefresh2 :exec
UPDATE voice_campaigns c SET state='completed',updated_at=now() WHERE state='active' AND NOT auto_new AND NOT EXISTS(SELECT 1 FROM voice_campaign_targets t WHERE t.campaign_id=c.id AND t.state IN ('pending','running'));

-- source: inline:Next
-- name: ServiceNext :exec
UPDATE ml_jobs SET status='retry_wait',lease_token=gen_random_uuid(),locked_at=NULL,locked_by='',retry_at=now(),updated_at=now() WHERE voice_campaign_target_id IS NOT NULL AND status='processing' AND (locked_at IS NULL OR locked_at<now()-interval '15 minutes');

-- source: inline:Next
-- name: ServiceNext2 :exec
UPDATE voice_campaign_targets t SET state='pending',lease_token=gen_random_uuid(),updated_at=now() FROM voice_campaigns c WHERE c.id=t.campaign_id AND c.state='active' AND t.state='running' AND t.updated_at<now()-interval '1 minute' AND NOT EXISTS(SELECT 1 FROM ml_jobs j WHERE j.id=t.stage_job_id AND j.status='processing');

-- source: inline:Next
-- name: ServiceNext3 :one
UPDATE voice_campaign_targets t SET state='running',lease_token=gen_random_uuid(),updated_at=now() WHERE t.id=(SELECT candidate.id FROM voice_campaign_targets candidate JOIN voice_campaigns c ON c.id=candidate.campaign_id WHERE c.state='active' AND EXISTS(SELECT 1 FROM users u WHERE u.id=c.user_id AND u.enabled AND u.deleted_at IS NULL) AND candidate.state='pending' AND candidate.retry_at<=now() AND NOT EXISTS(SELECT 1 FROM voice_campaign_targets active WHERE active.state='running') ORDER BY candidate.created_at,candidate.id LIMIT 1 FOR UPDATE OF candidate SKIP LOCKED) RETURNING t.id,t.campaign_id,t.video_id,t.lease_token,t.stage_job_id,t.attempts,t.origin;

-- source: inline:Next
-- name: ServiceNext4 :one
SELECT c.tenant_id::text,c.tenant_scoped,c.user_id,u.role::text FROM voice_campaigns c JOIN users u ON u.id=c.user_id WHERE c.id=$1;

-- source: inline:Heartbeat
-- name: ServiceHeartbeat :execrows
UPDATE voice_campaign_targets t SET updated_at=now() FROM voice_campaigns c WHERE t.id=$1 AND t.lease_token=$2 AND t.state='running' AND c.id=t.campaign_id AND c.state='active' AND EXISTS(SELECT 1 FROM users u WHERE u.id=c.user_id AND u.enabled AND u.deleted_at IS NULL);

-- source: inline:Finish
-- name: ServiceFinish :execrows
UPDATE voice_campaign_targets SET state=$3,last_error=$4,retry_at=now()+make_interval(secs=>$5),attempts=attempts+$6::integer,updated_at=now() WHERE id=$1 AND lease_token=$2 AND state='running';

-- source: inline:Finish
-- name: ServiceFinish2 :exec
UPDATE ml_jobs j SET status='cancelled',lease_token=gen_random_uuid(),locked_at=NULL,locked_by='',last_error='voice scope finished',updated_at=now() FROM voice_campaign_targets target WHERE target.id=$1 AND target.stage_created AND j.voice_campaign_target_id=target.id AND j.status IN ('queued','waiting_model','waiting_assets','retry_wait','paused');

-- source: inline:Finish
-- name: ServiceFinish3 :exec
UPDATE ml_jobs j SET voice_campaign_target_id=NULL FROM voice_campaign_targets target WHERE target.id=$1 AND j.voice_campaign_target_id=target.id AND (j.status IN ('succeeded','superseded','failed','cancelled') OR $2 IN ('completed','failed','cancelled')) AND j.status<>'processing';

-- source: inline:Finish
-- name: ServiceFinish4 :exec
UPDATE voice_campaigns SET last_error=$2,updated_at=now() WHERE id=$1;

-- source: inline:Assign
-- name: ServiceAssign :one
SELECT EXISTS(SELECT 1 FROM voice_campaign_targets t JOIN voice_campaigns c ON c.id=t.campaign_id WHERE t.id=$1 AND t.lease_token=$2 AND t.state='running' AND c.state='active');

-- source: inline:Assign
-- name: ServiceAssign2 :one
SELECT id,status,input_hash,prompt_version,voice_campaign_target_id,last_error,model_digest FROM ml_jobs WHERE video_id=$1 AND kind=$2 AND ((input_hash=$3 AND prompt_version=$4 AND model_digest IN ($5,$6)) OR status IN ('queued','processing','waiting_model','waiting_assets','retry_wait','paused')) ORDER BY (input_hash=$3 AND prompt_version=$4 AND model_digest IN ($5,$6)) DESC,updated_at DESC LIMIT 1 FOR UPDATE;

-- source: inline:Assign
-- name: ServiceAssign3 :one
INSERT INTO ml_jobs(video_id,kind,status,priority,input_hash,model_digest,prompt_version,voice_campaign_target_id) VALUES($1,$2,'queued',40,$3,$4,$5,$6) ON CONFLICT DO NOTHING RETURNING id;

-- source: inline:Assign
-- name: ServiceAssign4 :exec
UPDATE ml_jobs SET voice_campaign_target_id=$2,status=CASE WHEN status IN ('failed','cancelled','succeeded','superseded') OR (status='paused' AND last_error='voice campaign paused') THEN 'queued' ELSE status END,retry_at=CASE WHEN status IN ('failed','cancelled','succeeded','superseded') OR (status='paused' AND last_error='voice campaign paused') THEN now() ELSE retry_at END WHERE id=$1;

-- source: inline:Assign
-- name: ServiceAssign5 :exec
UPDATE voice_campaign_targets SET stage_created=CASE WHEN stage_job_id=$3 THEN stage_created OR $4 ELSE $4 END,stage_job_id=$3,updated_at=now() WHERE id=$1 AND lease_token=$2;
