-- InsertWebhook stores a subscription. The caller generated the secret and
-- sealed the header values. This row returns neither.
-- name: InsertWebhook :one
INSERT INTO webhooks (url, event_types, filter, active, description, secret, auto_clip, user_id, headers_ciphertext, header_names, delivery)
VALUES (
    sqlc.arg(url),
    sqlc.arg(event_types),
    sqlc.arg(filter)::jsonb,
    sqlc.arg(active),
    sqlc.arg(description),
    sqlc.arg(secret),
    sqlc.arg(auto_clip),
    sqlc.arg(user_id),
    sqlc.arg(headers_ciphertext),
    sqlc.arg(header_names),
    sqlc.arg(delivery)
)
RETURNING id, created_at, updated_at, url, event_types, filter, active, description, failure_streak, disabled_reason, auto_clip, user_id, header_names, delivery;

-- ListWebhooks is the admin catalog. Secrets and header values stay in the table.
-- name: ListWebhooks :many
SELECT id, created_at, updated_at, url, event_types, filter, active, description, failure_streak, disabled_reason, auto_clip, user_id, header_names, delivery
FROM webhooks
ORDER BY created_at, id;

-- ListWebhooksForUser is one account's catalog, with the newest delivery.
-- name: ListWebhooksForUser :many
SELECT w.id, w.created_at, w.updated_at, w.url, w.event_types, w.filter, w.active,
       w.description, w.failure_streak, w.disabled_reason, w.auto_clip, w.user_id, w.header_names, w.delivery,
       d.response_code AS last_response_code,
       d.created_at AS last_delivery_at
FROM webhooks w
LEFT JOIN LATERAL (
    SELECT response_code, created_at
    FROM webhook_deliveries
    WHERE webhook_id = w.id
    ORDER BY created_at DESC, id DESC
    LIMIT 1
) d ON TRUE
WHERE w.user_id = sqlc.arg(user_id)
ORDER BY w.created_at, w.id;

-- GetWebhook loads one subscription, including the signing secret and header
-- ciphertext, for delivery. Callers do not return the ciphertext.
-- name: GetWebhook :one
SELECT id, created_at, updated_at, url, event_types, filter, active, description, secret, failure_streak, disabled_reason, auto_clip, user_id, headers_ciphertext, header_names, delivery
FROM webhooks
WHERE id = sqlc.arg(id);

-- UpdateWebhook replaces the editable fields. Turning it back on clears the
-- auto-disable reason. The secret and owner stay put. Header ciphertext is
-- replaced only when the caller passes a new sealed value.
-- name: UpdateWebhook :one
UPDATE webhooks
SET url = sqlc.arg(url),
    event_types = sqlc.arg(event_types),
    filter = sqlc.arg(filter)::jsonb,
    active = sqlc.arg(active),
    description = sqlc.arg(description),
    auto_clip = sqlc.arg(auto_clip),
    headers_ciphertext = CASE WHEN sqlc.arg(set_headers)::boolean THEN sqlc.arg(headers_ciphertext) ELSE headers_ciphertext END,
    header_names = CASE WHEN sqlc.arg(set_headers)::boolean THEN sqlc.arg(header_names) ELSE header_names END,
    delivery = sqlc.arg(delivery),
    failure_streak = CASE WHEN sqlc.arg(active) THEN 0 ELSE failure_streak END,
    disabled_reason = CASE WHEN sqlc.arg(active) THEN '' ELSE disabled_reason END,
    updated_at = NOW()
WHERE id = sqlc.arg(id)
RETURNING id, created_at, updated_at, url, event_types, filter, active, description, failure_streak, disabled_reason, auto_clip, user_id, header_names, delivery;

-- SetWebhookActiveForUser turns one account's webhook on or off.
-- name: SetWebhookActiveForUser :one
UPDATE webhooks
SET active = sqlc.arg(active),
    failure_streak = CASE WHEN sqlc.arg(active) THEN 0 ELSE failure_streak END,
    disabled_reason = CASE WHEN sqlc.arg(active) THEN '' ELSE disabled_reason END,
    updated_at = NOW()
WHERE id = sqlc.arg(id)
  AND user_id = sqlc.arg(user_id)
RETURNING id, active;

-- RotateWebhookSecret replaces the signing secret. The caller shows it once.
-- name: RotateWebhookSecret :one
UPDATE webhooks
SET secret = sqlc.arg(secret), updated_at = NOW()
WHERE id = sqlc.arg(id)
RETURNING id;

-- DeleteWebhook removes a subscription and its delivery log.
-- name: DeleteWebhook :exec
DELETE FROM webhooks WHERE id = sqlc.arg(id);

-- ListActiveWebhookTargets is the fan-out set. The secret is loaded later, per delivery.
-- name: ListActiveWebhookTargets :many
SELECT id, event_types, filter, auto_clip, user_id
FROM webhooks
WHERE active;

-- StitchProjectOwner is the account that created a project.
-- name: StitchProjectOwner :one
SELECT created_by FROM stitch_projects WHERE id = sqlc.arg(id);

-- ListWebhookProjectEditors is the accounts granted editor on a project.
-- name: ListWebhookProjectEditors :many
SELECT user_id FROM stitch_project_grants WHERE project_id = sqlc.arg(project_id);

-- StitchExportOwner resolves a stitch render to its account and project.
-- name: StitchExportOwner :one
SELECT created_by, project_id FROM stitch_jobs WHERE id = sqlc.arg(id);

-- ClipExportOwner resolves a clip export to the account that rendered it.
-- name: ClipExportOwner :one
SELECT created_by FROM clip_exports WHERE id = sqlc.arg(id);

-- VideoOwner is the account that archived a video.
-- name: VideoOwner :one
SELECT archived_by FROM videos WHERE id = sqlc.arg(id);

-- InsertWebhookDelivery queues one POST. A repeat event does not add a second row.
-- name: InsertWebhookDelivery :exec
INSERT INTO webhook_deliveries (webhook_id, event_id)
VALUES (sqlc.arg(webhook_id), sqlc.arg(event_id))
ON CONFLICT (webhook_id, event_id) DO NOTHING;

-- InsertWebhookDeliveryReturning queues one POST and returns its id for an immediate send.
-- name: InsertWebhookDeliveryReturning :one
INSERT INTO webhook_deliveries (webhook_id, event_id)
VALUES (sqlc.arg(webhook_id), sqlc.arg(event_id))
ON CONFLICT (webhook_id, event_id) DO NOTHING
RETURNING id;

-- ListWebhookDeliveries is the log for one subscription, newest first.
-- name: ListWebhookDeliveries :many
SELECT id, webhook_id, event_id, status, attempt, response_code, latency_ms, next_attempt_at, last_error, created_at
FROM webhook_deliveries
WHERE webhook_id = sqlc.arg(webhook_id)
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(row_limit);

-- RedeliverWebhook opens a fresh retry window for one logged delivery.
-- name: RedeliverWebhook :one
UPDATE webhook_deliveries
SET status = 'pending',
    attempt = 0,
    next_attempt_at = NOW(),
    last_error = ''
WHERE id = sqlc.arg(id)
  AND webhook_id = sqlc.arg(webhook_id)
RETURNING id, status;

-- ClaimDueWebhookDelivery leases one due POST. The two-minute lease stops a
-- second worker from sending it again while the HTTP call is in flight.
-- name: ClaimDueWebhookDelivery :one
UPDATE webhook_deliveries AS d
SET attempt = d.attempt + 1,
    next_attempt_at = NOW() + INTERVAL '2 minutes'
WHERE d.id = (
    SELECT d2.id
    FROM webhook_deliveries d2
    JOIN webhooks w ON w.id = d2.webhook_id
    WHERE d2.status IN ('pending', 'failed')
      AND d2.next_attempt_at <= NOW()
      AND w.active
    ORDER BY d2.next_attempt_at, d2.id
    LIMIT 1
    FOR UPDATE OF d2 SKIP LOCKED
)
RETURNING d.id, d.webhook_id, d.event_id, d.attempt, d.created_at;

-- FinishWebhookDelivery records the HTTP result.
-- name: FinishWebhookDelivery :exec
UPDATE webhook_deliveries
SET status = sqlc.arg(status),
    response_code = sqlc.narg(response_code),
    latency_ms = sqlc.narg(latency_ms),
    next_attempt_at = sqlc.arg(next_attempt_at),
    last_error = sqlc.arg(last_error)
WHERE id = sqlc.arg(id);

-- NoteWebhookSuccess clears the failure streak after a 2xx delivery.
-- name: NoteWebhookSuccess :exec
UPDATE webhooks
SET failure_streak = 0,
    disabled_reason = '',
    updated_at = NOW()
WHERE id = sqlc.arg(id)
  AND active;

-- NoteWebhookFailure counts a delivery that exhausted its retry window.
-- Five in a row turns the subscription off.
-- name: NoteWebhookFailure :one
UPDATE webhooks
SET failure_streak = failure_streak + 1,
    active = CASE WHEN failure_streak + 1 >= sqlc.arg(streak_limit) THEN FALSE ELSE active END,
    disabled_reason = CASE
        WHEN failure_streak + 1 >= sqlc.arg(streak_limit) THEN 'repeated delivery failures'
        ELSE disabled_reason
    END,
    updated_at = NOW()
WHERE id = sqlc.arg(id)
RETURNING active, failure_streak, disabled_reason;

-- CountFailureDisabledWebhooks drives the admin home banner.
-- name: CountFailureDisabledWebhooks :one
SELECT COUNT(*)::bigint AS count
FROM webhooks
WHERE NOT active
  AND disabled_reason <> '';

-- GetDomainEvent loads the payload for one delivery.
-- name: GetDomainEvent :one
SELECT id, type, created_at, video_id, data
FROM domain_events
WHERE id = sqlc.arg(id);

-- GetStitchProjectEvent is the payload for stitch.project_created and stitch.project_updated.
-- name: GetStitchProjectEvent :one
SELECT id, title, folder_id
FROM stitch_projects
WHERE id = sqlc.arg(id);

-- SetWatchedChannelLive records the stream URL from the latest scan.
-- An empty live_url means the channel is not live.
-- name: SetWatchedChannelLive :exec
UPDATE watched_channels
SET live_url = sqlc.arg(live_url),
    live_started_at = sqlc.narg(live_started_at),
    updated_at = NOW()
WHERE id = sqlc.arg(id);

-- GetStitchExportForPublish resolves a finished stitch render for YouTube.
-- name: GetStitchExportForPublish :one
SELECT id, created_by, project_id, status, file_path, size_bytes, duration_seconds,
       COALESCE(render_kind, 'export') AS render_kind, title
FROM stitch_jobs
WHERE id = sqlc.arg(id);

-- GetClipExportForPublish resolves a finished clip export for YouTube.
-- name: GetClipExportForPublish :one
SELECT id, created_by, status, file_path, size_bytes
FROM clip_exports
WHERE id = sqlc.arg(id);

-- GetYouTubeUploadByExport loads the durable tracking row for one export.
-- name: GetYouTubeUploadByExport :one
SELECT export_kind, export_id, project_id, status, youtube_video_id, privacy,
       scheduled_publish_at, uploaded_at, processing_status, file_deleted_at,
       file_size_bytes, file_modified_at_ns,
       last_error, created_at, updated_at, deleted_at,
       reconcile_authorized_by, reconcile_reason, reconcile_authorized_at, reconcile_consumed_at, readback_account_id
FROM youtube_uploads
WHERE export_kind = sqlc.arg(export_kind) AND export_id = sqlc.arg(export_id);

-- UpdateYouTubeUploadVisibility reconciles metadata after YouTube accepted an explicit visibility update.
-- name: UpdateYouTubeUploadVisibility :execrows
UPDATE youtube_uploads
SET privacy = sqlc.arg(privacy),
    scheduled_publish_at = sqlc.narg(scheduled_publish_at),
    updated_at = NOW()
WHERE youtube_video_id = sqlc.arg(youtube_video_id)
  AND status = 'uploaded';

-- MarkYouTubeUploadDeleted preserves the export audit row after confirmed remote deletion.
-- name: MarkYouTubeUploadDeleted :execrows
UPDATE youtube_uploads
SET status = 'deleted', deleted_at = NOW(), updated_at = NOW()
WHERE youtube_video_id = sqlc.arg(youtube_video_id)
  AND status = 'uploaded';

-- ListYouTubeUploadsByExportIDs batches tracking reads for one visible exports page.
-- name: ListYouTubeUploadsByExportIDs :many
SELECT export_kind, export_id, project_id, status, youtube_video_id, privacy,
       scheduled_publish_at, uploaded_at, processing_status, file_deleted_at,
       file_size_bytes, file_modified_at_ns,
       last_error, created_at, updated_at, deleted_at,
       reconcile_authorized_by, reconcile_reason, reconcile_authorized_at, reconcile_consumed_at, readback_account_id
FROM youtube_uploads
WHERE export_kind = sqlc.arg(export_kind) AND export_id = ANY(sqlc.arg(export_ids)::uuid[]);

-- ListYouTubeUploadsByProject loads upload badges for an already-authorized project.
-- name: ListYouTubeUploadsByProject :many
SELECT export_kind, export_id, project_id, status, youtube_video_id, privacy,
       scheduled_publish_at, uploaded_at, processing_status, file_deleted_at,
       file_size_bytes, file_modified_at_ns,
       last_error, created_at, updated_at, deleted_at,
       reconcile_authorized_by, reconcile_reason, reconcile_authorized_at, reconcile_consumed_at, readback_account_id
FROM youtube_uploads
WHERE project_id = sqlc.arg(project_id)
ORDER BY COALESCE(uploaded_at, updated_at) DESC, export_id DESC;

-- LatestReadyYouTubeExport resolves recovery to the newest usable render.
-- name: YouTubeProjectRecoveryAuthorized :one
SELECT EXISTS (
    SELECT 1 FROM youtube_uploads WHERE project_id = sqlc.arg(project_id)
      AND status IN ('unknown', 'uploading')
      AND reconcile_authorized_at IS NOT NULL AND reconcile_consumed_at IS NULL
)::boolean;

-- LatestReadyYouTubeExport resolves recovery to the newest usable render.
-- name: LatestReadyYouTubeExport :one
SELECT id FROM stitch_jobs
WHERE project_id = sqlc.arg(project_id)
  AND status = 'ready' AND COALESCE(render_kind, 'export') = 'export'
  AND superseded_at IS NULL AND file_deleted_at IS NULL AND file_path <> ''
ORDER BY project_revision DESC, created_at DESC, id DESC LIMIT 1;

-- PrepareYouTubeProjectRecovery copies an open project authorization onto the
-- chosen newest export. The caller holds the project lock and claims in this transaction.
-- name: PrepareYouTubeProjectRecovery :execrows
INSERT INTO youtube_uploads (export_kind, export_id, project_id, status, privacy,
    scheduled_publish_at, file_size_bytes, file_modified_at_ns,
    reconcile_authorized_by, reconcile_reason, reconcile_authorized_at)
SELECT 'stitch', sqlc.arg(export_id), sqlc.arg(project_id), 'unknown', sqlc.arg(privacy),
    sqlc.narg(scheduled_publish_at), sqlc.arg(file_size_bytes), sqlc.arg(file_modified_at_ns),
    u.reconcile_authorized_by, u.reconcile_reason, u.reconcile_authorized_at
FROM youtube_uploads u
WHERE u.project_id = sqlc.arg(project_id)
  AND u.status IN ('unknown', 'uploading')
  AND u.reconcile_authorized_at IS NOT NULL AND u.reconcile_consumed_at IS NULL
ORDER BY u.reconcile_authorized_at DESC, u.export_id LIMIT 1
ON CONFLICT (export_kind, export_id) DO UPDATE
SET reconcile_authorized_by = EXCLUDED.reconcile_authorized_by,
    reconcile_reason = EXCLUDED.reconcile_reason,
    reconcile_authorized_at = EXCLUDED.reconcile_authorized_at,
    reconcile_consumed_at = NULL
WHERE youtube_uploads.status IN ('unknown', 'failed', 'deleted')
   OR (youtube_uploads.status = 'uploading' AND (
       youtube_uploads.reconcile_consumed_at IS NULL AND youtube_uploads.reconcile_authorized_at IS NOT NULL
       OR youtube_uploads.updated_at < NOW() - INTERVAL '6 hours'
       OR btrim(youtube_uploads.youtube_video_id) <> ''));

-- RetireYouTubeRecoveryHolds preserves the older attempts as stopped audit rows.
-- This runs only after the newest export was claimed with project authorization.
-- name: RetireYouTubeRecoveryHolds :exec
UPDATE youtube_uploads
SET status = 'failed',
    last_error = 'Replaced by authorized recovery using export ' || sqlc.arg(export_id)::uuid::text,
    reconcile_consumed_at = CASE WHEN reconcile_authorized_at IS NOT NULL THEN NOW() ELSE reconcile_consumed_at END,
    updated_at = NOW()
WHERE project_id = sqlc.arg(project_id)
  AND NOT (export_kind = 'stitch' AND export_id = sqlc.arg(export_id))
  AND status IN ('unknown', 'uploading');

-- ClaimYouTubeUpload atomically prevents another request from uploading the same export.
-- A failed attempt may be retried; unknown outcomes and successful uploads require reconciliation.
-- name: ClaimYouTubeUpload :one
WITH export_lock AS MATERIALIZED (
    SELECT pg_advisory_xact_lock(hashtextextended('stitch-export:' || sqlc.arg(export_id)::uuid::text, 0))
    WHERE sqlc.arg(export_kind)::text = 'stitch'
), eligible AS MATERIALIZED (
    SELECT 1 FROM export_lock
    WHERE EXISTS (SELECT 1 FROM stitch_jobs WHERE id=sqlc.arg(export_id)::uuid AND file_deleted_at IS NULL AND COALESCE(file_path,'') <> '')
         OR EXISTS (SELECT 1 FROM youtube_uploads yu JOIN stitch_jobs sj ON sj.id=yu.export_id
                    WHERE yu.export_kind='stitch' AND yu.export_id=sqlc.arg(export_id)::uuid
                      AND yu.status IN ('failed', 'deleted') AND sj.file_path<>'' AND sj.file_deleted_at IS NULL)
    UNION ALL
    SELECT 1 WHERE sqlc.arg(export_kind)::text <> 'stitch'
)
INSERT INTO youtube_uploads (export_kind, export_id, project_id, status, privacy, scheduled_publish_at, file_size_bytes, file_modified_at_ns, last_error)
SELECT sqlc.arg(export_kind), sqlc.arg(export_id), sqlc.narg(project_id), 'uploading', sqlc.arg(privacy), sqlc.narg(scheduled_publish_at), sqlc.arg(file_size_bytes), sqlc.arg(file_modified_at_ns), ''
FROM eligible
ON CONFLICT (export_kind, export_id) DO UPDATE
SET project_id = EXCLUDED.project_id,
    status = 'uploading',
    youtube_video_id = '',
    readback_account_id = NULL,
    privacy = EXCLUDED.privacy,
    scheduled_publish_at = EXCLUDED.scheduled_publish_at,
    uploaded_at = NULL,
    processing_status = '',
    file_deleted_at = NULL,
    deleted_at = NULL,
    file_size_bytes = EXCLUDED.file_size_bytes,
    file_modified_at_ns = EXCLUDED.file_modified_at_ns,
    last_error = '',
    updated_at = NOW(),
    reconcile_consumed_at = CASE
        WHEN youtube_uploads.reconcile_authorized_at IS NOT NULL
         AND youtube_uploads.reconcile_consumed_at IS NULL
        THEN NOW()
        ELSE youtube_uploads.reconcile_consumed_at
    END
WHERE youtube_uploads.status IN ('failed', 'deleted')
   OR (
        sqlc.arg(allow_reconcile)::boolean
        AND youtube_uploads.status IN ('unknown', 'uploading')
        AND youtube_uploads.reconcile_authorized_at IS NOT NULL
        AND youtube_uploads.reconcile_consumed_at IS NULL
   )
   OR (
        sqlc.arg(allow_reupload)::boolean
        AND youtube_uploads.status = 'uploaded'
   )
RETURNING export_kind, export_id, status;

-- FinishYouTubeUpload records a confirmed YouTube resource before file cleanup.
-- name: FinishYouTubeUpload :execrows
UPDATE youtube_uploads
SET status = 'uploaded',
    youtube_video_id = sqlc.arg(youtube_video_id),
    processing_status = sqlc.arg(processing_status),
    uploaded_at = NOW(),
    last_error = '',
    updated_at = NOW()
WHERE export_kind = sqlc.arg(export_kind) AND export_id = sqlc.arg(export_id)
  AND status IN ('uploading', 'unknown')
  AND youtube_video_id = sqlc.arg(youtube_video_id)
  AND (reconcile_authorized_at IS NULL OR reconcile_consumed_at IS NOT NULL);

-- name: RecordAcceptedYouTubeVideo :execrows
UPDATE youtube_uploads
SET youtube_video_id = sqlc.arg(youtube_video_id), readback_account_id = sqlc.arg(account_id), updated_at = now()
WHERE export_kind = sqlc.arg(export_kind) AND export_id = sqlc.arg(export_id)
  AND status = 'uploading' AND btrim(youtube_video_id) = '';

-- name: ListYouTubeReadbackPending :many
SELECT export_kind, export_id, project_id, youtube_video_id, readback_account_id, privacy, scheduled_publish_at
FROM youtube_uploads
WHERE status IN ('uploading', 'unknown') AND btrim(youtube_video_id) <> ''
  AND processing_status NOT IN ('failed', 'terminated')
  AND updated_at <= now() - interval '15 minutes'
  AND (reconcile_authorized_at IS NULL OR reconcile_consumed_at IS NOT NULL)
ORDER BY updated_at, export_id LIMIT 20;

-- name: NoteYouTubeReadbackPending :exec
UPDATE youtube_uploads
SET status = 'unknown', updated_at = now(), last_error = sqlc.arg(message),
    processing_status = COALESCE(NULLIF(sqlc.arg(processing_status)::text, ''), processing_status)
WHERE export_kind = sqlc.arg(export_kind) AND export_id = sqlc.arg(export_id)
  AND youtube_video_id = sqlc.arg(youtube_video_id)
  AND status IN ('uploading', 'unknown');

-- MarkYouTubeUploadOutcome keeps ambiguous remote outcomes from automatic retry.
-- name: MarkYouTubeUploadOutcome :exec
UPDATE youtube_uploads
SET status = sqlc.arg(status),
    youtube_video_id = COALESCE(NULLIF(sqlc.arg(youtube_video_id), ''), youtube_video_id),
    processing_status = COALESCE(NULLIF(sqlc.arg(processing_status), ''), processing_status),
    last_error = sqlc.arg(last_error), updated_at = NOW()
WHERE export_kind = sqlc.arg(export_kind) AND export_id = sqlc.arg(export_id)
  AND status = 'uploading';

-- MarkYouTubeUploadFileDeleted records that a confirmed upload's local file is gone.
-- name: MarkYouTubeUploadFileDeleted :exec
UPDATE youtube_uploads
SET file_deleted_at = NOW(), updated_at = NOW()
WHERE export_kind = sqlc.arg(export_kind) AND export_id = sqlc.arg(export_id)
  AND status = 'uploaded';

-- CountOtherExportsUsingPath prevents removing a file shared by another export row.
-- name: CountOtherExportsUsingPath :one
SELECT (
    (SELECT COUNT(*) FROM clip_exports ce WHERE ce.file_path = sqlc.arg(file_path)
       AND NOT (sqlc.arg(export_kind) = 'clip' AND ce.id = sqlc.arg(export_id)))
  + (SELECT COUNT(*) FROM stitch_jobs sj WHERE sj.file_path = sqlc.arg(file_path)
       AND NOT (sqlc.arg(export_kind) = 'stitch' AND sj.id = sqlc.arg(export_id)))
)::bigint AS count;

-- ListNotUploaded returns finished exports visible to the caller that lack a confirmed upload.
-- hide_inflight omits rows still marked unknown or uploading, so a desk page is a page of
-- videos that can be opened. Leave it false to include uploads awaiting reconciliation.
-- portrait is true when the stored stitch orientation is 9:16 or portrait.
-- name: ListNotUploaded :many
(SELECT 'clip'::text AS export_kind, ce.id AS export_id, NULL::uuid AS project_id,
        'Rewind export'::text AS title, ce.created_at,
        COALESCE(yu.status, '') AS upload_status, yu.youtube_video_id,
        yu.privacy, yu.scheduled_publish_at, yu.last_error,
        FALSE AS portrait, yu.updated_at AS upload_updated_at, yu.export_id AS upload_export_id,
        COALESCE(yu.reconcile_authorized_at IS NOT NULL AND yu.reconcile_consumed_at IS NULL, FALSE)::boolean AS reconcile_open,
        ce.id AS recovery_export_id
 FROM clip_exports ce
 LEFT JOIN youtube_uploads yu ON yu.export_kind = 'clip' AND yu.export_id = ce.id
 WHERE ce.status = 'ready' AND ce.file_path <> ''
   AND (sqlc.arg(is_admin)::boolean OR ce.created_by = sqlc.arg(user_id))
   AND COALESCE(yu.status, '') <> 'uploaded'
   AND (NOT sqlc.arg(hide_inflight)::boolean OR COALESCE(yu.status, '') NOT IN ('unknown', 'uploading')))
UNION ALL
(SELECT 'stitch'::text, sj.id, sj.project_id, sj.title, sj.created_at,
        COALESCE(yu.status, ''), yu.youtube_video_id,
        yu.privacy, yu.scheduled_publish_at, yu.last_error,
        COALESCE(sj.queue_orientation, '') IN ('9:16', 'portrait') AS portrait,
        yu.updated_at, yu.export_id,
        COALESCE(yu.reconcile_authorized_at IS NOT NULL AND yu.reconcile_consumed_at IS NULL, FALSE)::boolean,
        latest.id
 FROM stitch_jobs sj
 LEFT JOIN LATERAL (
     SELECT j.id FROM stitch_jobs j
     WHERE j.project_id = sj.project_id AND j.status = 'ready'
       AND COALESCE(j.render_kind, 'export') = 'export'
       AND j.superseded_at IS NULL AND j.file_deleted_at IS NULL AND j.file_path <> ''
     ORDER BY j.project_revision DESC, j.created_at DESC, j.id DESC LIMIT 1
 ) latest ON TRUE
 LEFT JOIN LATERAL (
     SELECT u.* FROM youtube_uploads u
     WHERE (u.export_kind = 'stitch' AND u.export_id = sj.id)
        OR (u.project_id = sj.project_id AND u.status IN ('uploading', 'unknown', 'uploaded'))
     ORDER BY CASE
         WHEN u.status = 'uploaded' THEN 0
         WHEN u.status = 'uploading' AND btrim(u.youtube_video_id) = ''
              AND u.updated_at >= NOW() - INTERVAL '6 hours'
              AND NOT (u.reconcile_authorized_at IS NOT NULL AND u.reconcile_consumed_at IS NULL) THEN 1
         WHEN u.status = 'unknown' OR (u.status = 'uploading' AND (
             btrim(u.youtube_video_id) <> '' OR u.updated_at < NOW() - INTERVAL '6 hours'
             OR (u.reconcile_authorized_at IS NOT NULL AND u.reconcile_consumed_at IS NULL))) THEN 2
         ELSE 3 END, (u.reconcile_authorized_at IS NOT NULL AND u.reconcile_consumed_at IS NULL) DESC,
         u.updated_at, u.export_id
     LIMIT 1
 ) yu ON TRUE
 WHERE sj.status = 'ready' AND sj.superseded_at IS NULL AND COALESCE(sj.render_kind, 'export') = 'export' AND sj.file_path <> ''
   AND (sqlc.arg(is_admin)::boolean OR sj.created_by = sqlc.arg(user_id) OR EXISTS (
       SELECT 1 FROM stitch_project_grants grant_row
       WHERE grant_row.project_id = sj.project_id AND grant_row.user_id = sqlc.arg(user_id)
   ))
   AND COALESCE(yu.status, '') <> 'uploaded'
   AND (NOT sqlc.arg(hide_inflight)::boolean OR COALESCE(yu.status, '') NOT IN ('unknown', 'uploading')))
ORDER BY created_at DESC, export_id DESC
LIMIT sqlc.arg(row_limit) OFFSET sqlc.arg(row_offset);

-- InsertYouTubeAccount stores OAuth client material. The secret and refresh
-- token are not returned.
-- name: InsertYouTubeAccount :one
INSERT INTO youtube_accounts (label, channel_id, client_id, client_secret, refresh_token, active)
VALUES (
    sqlc.arg(label),
    sqlc.narg(channel_id),
    sqlc.arg(client_id),
    sqlc.arg(client_secret),
    sqlc.arg(refresh_token),
    TRUE
)
RETURNING id, label, channel_id, active, created_at;

-- ListYouTubeAccounts is the public catalog. Tokens stay in the table.
-- name: ListYouTubeAccounts :many
SELECT id, label, channel_id, active, created_at, (refresh_token <> '') AS connected
FROM youtube_accounts
ORDER BY created_at, id;

-- ListActiveYouTubeCredentials is only for the upload client.
-- name: ListActiveYouTubeCredentials :many
SELECT id, label, channel_id, client_id, client_secret, refresh_token
FROM youtube_accounts
WHERE active
ORDER BY created_at, id;

-- UpdateYouTubeAccountSecrets replaces stored OAuth material and turns the row back on.
-- name: UpdateYouTubeAccountSecrets :exec
UPDATE youtube_accounts
SET label = sqlc.arg(label),
    channel_id = sqlc.narg(channel_id),
    client_id = sqlc.arg(client_id),
    client_secret = sqlc.arg(client_secret),
    refresh_token = sqlc.arg(refresh_token),
    active = TRUE,
    updated_at = NOW()
WHERE id = sqlc.arg(id);

-- SetYouTubeRefreshToken saves a token from the OAuth callback.
-- name: SetYouTubeRefreshToken :exec
UPDATE youtube_accounts
SET refresh_token = sqlc.arg(refresh_token),
    active = TRUE,
    updated_at = NOW()
WHERE id = sqlc.arg(id);

-- GetYouTubeAccountSecrets loads one row for the OAuth callback.
-- name: GetYouTubeAccountSecrets :one
SELECT id, label, channel_id, client_id, client_secret, refresh_token, active
FROM youtube_accounts
WHERE id = sqlc.arg(id);

-- DeactivateYouTubeAccount turns an account off and drops its tokens.
-- name: DeactivateYouTubeAccount :exec
UPDATE youtube_accounts
SET active = FALSE,
    client_secret = '',
    refresh_token = '',
    updated_at = NOW()
WHERE id = sqlc.arg(id);

-- LockYouTubeProjectPublish serializes publish, attach, and authorize for one project.
-- One project gets one YouTube video. A second destination channel waits on this lock.
-- name: LockYouTubeProjectPublish :exec
SELECT pg_advisory_xact_lock(hashtextextended('youtube-project:' || sqlc.arg(project_id)::text, 0));

-- ListYouTubePublishRows loads the project rows and this export's row.
-- name: ListYouTubePublishRows :many
SELECT export_kind, export_id, status, youtube_video_id, privacy,
       scheduled_publish_at, updated_at,
       CASE
           WHEN reconcile_authorized_at IS NOT NULL AND reconcile_consumed_at IS NULL THEN TRUE
           ELSE FALSE
       END AS reconcile_open
FROM youtube_uploads
WHERE (sqlc.narg(project_id)::uuid IS NOT NULL AND project_id = sqlc.narg(project_id)::uuid)
   OR (export_kind = sqlc.arg(export_kind) AND export_id = sqlc.arg(export_id));

-- StitchProjectYouTubeVideoID reads the id copied onto the project at confirm time.
-- name: StitchProjectYouTubeVideoID :one
SELECT COALESCE(youtube_video_id, '')::text AS youtube_video_id
FROM stitch_projects
WHERE id = sqlc.arg(id);

-- SetProjectYouTubeIDIfBlank copies a confirmed id onto a project that is still blank.
-- name: SetProjectYouTubeIDIfBlank :execrows
UPDATE stitch_projects
SET youtube_video_id = sqlc.arg(youtube_video_id),
    updated_at = NOW()
WHERE id = sqlc.arg(id)
  AND COALESCE(btrim(youtube_video_id), '') = '';

-- SetProjectYouTubeID replaces the project id after a confirmed reupload.
-- name: SetProjectYouTubeID :exec
UPDATE stitch_projects
SET youtube_video_id = sqlc.arg(youtube_video_id),
    updated_at = NOW()
WHERE id = sqlc.arg(id);

-- SetCalendarYouTubeIDByProject points the project's calendar rows at the new video.
-- name: SetCalendarYouTubeIDByProject :exec
UPDATE calendar_items
SET youtube_video_id = sqlc.arg(youtube_video_id),
    updated_at = NOW()
WHERE project_id = sqlc.arg(project_id);

-- YouTubeFailureAlreadyRecorded is true when this export already emitted this error.
-- name: YouTubeFailureAlreadyRecorded :one
SELECT EXISTS (
    SELECT 1 FROM domain_events
    WHERE type = 'youtube.failed'
      AND data->>'export_id' = sqlc.arg(export_id)::text
      AND data->>'error' = sqlc.arg(error)::text
) AS recorded;

-- LockOldestYouTubeHold locks the stuck upload a person can attach or authorize.
-- A fresh uploading row with no video id is still in progress and is not selected.
-- name: LockOldestYouTubeHold :one
SELECT export_kind, export_id, status, youtube_video_id, privacy, scheduled_publish_at, updated_at
FROM youtube_uploads
WHERE project_id = sqlc.arg(project_id)
  AND (
        status = 'unknown'
        OR (status = 'uploading' AND reconcile_authorized_at IS NOT NULL AND reconcile_consumed_at IS NULL)
        OR (status = 'uploading' AND btrim(youtube_video_id) <> '')
        OR (
            status = 'uploading'
            AND btrim(youtube_video_id) = ''
            AND updated_at < NOW() - INTERVAL '6 hours'
        )
      )
ORDER BY updated_at, export_id
LIMIT 1
FOR UPDATE;

-- AuthorizeYouTubeReconcile records the person and the reason for one new attempt.
-- Authorization does not prove a transfer is running; only ClaimYouTubeUpload does.
-- name: AuthorizeYouTubeReconcile :one
UPDATE youtube_uploads
SET reconcile_authorized_by = sqlc.arg(person_id),
    status = 'unknown',
    reconcile_reason = sqlc.arg(reason),
    reconcile_authorized_at = NOW(),
    reconcile_consumed_at = NULL,
    updated_at = NOW()
WHERE export_kind = sqlc.arg(export_kind)
  AND export_id = sqlc.arg(export_id)
  AND project_id = sqlc.arg(project_id)
  AND (
        status = 'unknown'
        OR (status = 'uploading' AND reconcile_authorized_at IS NOT NULL AND reconcile_consumed_at IS NULL)
        OR (status = 'uploading' AND btrim(youtube_video_id) <> '')
        OR (
            status = 'uploading'
            AND btrim(youtube_video_id) = ''
            AND updated_at < NOW() - INTERVAL '6 hours'
        )
      )
RETURNING export_kind, export_id, privacy, scheduled_publish_at, youtube_video_id;

-- AttachYouTubeHold stores a person-confirmed video id on the stuck upload row.
-- name: AttachYouTubeHold :execrows
UPDATE youtube_uploads
SET status = 'uploaded',
    youtube_video_id = sqlc.arg(youtube_video_id),
    processing_status = CASE
        WHEN processing_status IN ('processing', 'succeeded') THEN processing_status
        ELSE 'succeeded'
    END,
    uploaded_at = COALESCE(uploaded_at, NOW()),
    last_error = '',
    updated_at = NOW()
WHERE export_kind = sqlc.arg(export_kind)
  AND export_id = sqlc.arg(export_id)
  AND status IN ('unknown', 'uploading');
