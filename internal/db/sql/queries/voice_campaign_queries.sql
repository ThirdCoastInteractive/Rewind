-- Explicit scoped authorization bypasses broad queue pause, never broad selection.
-- name: ClaimVoiceCampaignMLJob :one
WITH exhausted AS (
 UPDATE ml_jobs SET status='failed',
   last_error=CASE WHEN btrim(COALESCE(last_error,'')) = '' THEN 'attempt cap reached before claim' ELSE last_error || '; attempt cap reached before claim' END,
   locked_at=NULL,locked_by='',updated_at=now()
 WHERE id=sqlc.arg(job_id) AND voice_campaign_target_id IS NOT NULL
   AND status IN ('queued','waiting_model','waiting_assets','retry_wait')
   AND attempt_cap_count>=GREATEST(COALESCE(NULLIF(sqlc.arg(max_attempts)::int,0),50),1)
 RETURNING id
)
UPDATE ml_jobs j SET status='processing',locked_at=now(),locked_by=sqlc.arg(worker_id),lease_token=gen_random_uuid(),
 attempts=j.attempts+1,attempt_cap_count=j.attempt_cap_count+1,updated_at=now()
WHERE j.id=sqlc.arg(job_id) AND j.voice_campaign_target_id=sqlc.arg(target_id)
 AND j.kind IN ('audio_events','diarize','voice_match')
 AND j.status IN ('queued','waiting_model','waiting_assets','retry_wait') AND j.retry_at<=now()
 AND j.attempt_cap_count<GREATEST(COALESCE(NULLIF(sqlc.arg(max_attempts)::int,0),50),1)
 AND EXISTS(SELECT 1 FROM voice_campaign_targets t JOIN voice_campaigns c ON c.id=t.campaign_id
   WHERE t.id=sqlc.arg(target_id) AND t.lease_token=sqlc.arg(target_lease) AND t.state='running' AND c.state='active' AND EXISTS(SELECT 1 FROM users u WHERE u.id=c.user_id AND u.enabled AND u.deleted_at IS NULL))
 AND NOT EXISTS(SELECT 1 FROM ml_jobs active WHERE active.status='processing' AND active.voice_campaign_target_id IS NOT NULL AND active.locked_at>now()-interval '15 minutes')
RETURNING j.*;
