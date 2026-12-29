-- ListCreators returns active creators and UUID-linked channel statistics.
-- ListCreatorNameOptions is the lightweight creator filter used on the video library shell.
-- name: ListCreatorNameOptions :many
SELECT id, name
FROM creators
WHERE archived_at IS NULL
ORDER BY name;

-- name: ListCreators :many
SELECT c.id, c.created_at, c.updated_at, c.name, c.notes, c.search::text AS search, c.archived_at, COUNT(ch.id)::bigint AS channel_count,
       COALESCE(SUM(vstats.total_size_bytes), 0)::bigint AS total_size_bytes
FROM creators c
LEFT JOIN channels ch ON ch.creator_id = c.id AND ch.deleted_at IS NULL
LEFT JOIN LATERAL (
  SELECT SUM(v.file_size)::bigint AS total_size_bytes
  FROM videos v WHERE v.channel_row_id = ch.id AND v.media <> 'metadata' AND v.deleted_at IS NULL
) vstats ON TRUE
WHERE c.archived_at IS NULL
GROUP BY c.id
ORDER BY c.name;

-- GetCreatorHistorical fetches a creator by id, including archived rows with text-safe search.
-- name: GetCreatorHistorical :one
SELECT id, created_at, updated_at, name, notes, search::text AS search, archived_at,
       auto_analyze, analyze_priority, analyses
FROM creators WHERE id = sqlc.arg(id);

-- ListCreatorChannelSnapshots returns all channels and UUID-linked statistics.
-- name: ListCreatorChannelSnapshots :many
SELECT c.id, COALESCE(c.creator_id::text, '')::text AS creator_id,
       COALESCE(NULLIF(BTRIM(c.uploader), ''), meta.channel_name, meta.uploader_name, '')::text AS name,
       COALESCE(NULLIF(BTRIM(c.uploader), ''), '')::text AS stored_name,
       COALESCE(meta.channel_name, '')::text AS metadata_channel_name,
       COALESCE(meta.uploader_name, '')::text AS metadata_uploader_name,
       c.platform,
       COALESCE(NULLIF(meta.uploader_id, ''), NULLIF(meta.channel_id, ''), c.identity_key)::text AS handle,
       COALESCE(NULLIF(meta.channel_url, ''), NULLIF(meta.uploader_url, ''), c.canonical_url)::text AS url,
       c.updated_at,
       COUNT(v.id)::bigint AS video_count,
       COALESCE(SUM(v.duration_seconds), 0)::bigint AS total_duration_seconds,
       COALESCE(SUM(v.file_size), 0)::bigint AS total_size_bytes
FROM channels c
LEFT JOIN LATERAL (
  SELECT NULLIF(BTRIM(v.info->>'channel'), '') AS channel_name,
         NULLIF(BTRIM(v.info->>'uploader'), '') AS uploader_name,
         NULLIF(BTRIM(v.info->>'uploader_id'), '') AS uploader_id,
         NULLIF(BTRIM(v.info->>'channel_id'), '') AS channel_id,
         NULLIF(BTRIM(v.info->>'channel_url'), '') AS channel_url,
         NULLIF(BTRIM(v.info->>'uploader_url'), '') AS uploader_url
  FROM videos v
  WHERE v.channel_row_id = c.id
    AND NULLIF(BTRIM(c.uploader), '') IS NULL
    AND v.deleted_at IS NULL
    AND (NULLIF(BTRIM(v.info->>'channel'), '') IS NOT NULL
      OR NULLIF(BTRIM(v.info->>'uploader'), '') IS NOT NULL
      OR NULLIF(BTRIM(v.info->>'uploader_id'), '') IS NOT NULL
      OR NULLIF(BTRIM(v.info->>'channel_id'), '') IS NOT NULL
      OR NULLIF(BTRIM(v.info->>'channel_url'), '') IS NOT NULL
      OR NULLIF(BTRIM(v.info->>'uploader_url'), '') IS NOT NULL)
  ORDER BY CASE WHEN COALESCE(NULLIF(BTRIM(v.info->>'channel'), ''), NULLIF(BTRIM(v.info->>'uploader'), '')) IS NOT NULL
                     AND COALESCE(NULLIF(BTRIM(v.info->>'channel'), ''), NULLIF(BTRIM(v.info->>'uploader'), '')) !~* '^([0-9]+|UC[A-Za-z0-9_-]{20,}|[0-9a-f]{32,64}|[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12})$'
                     AND COALESCE(NULLIF(BTRIM(v.info->>'channel'), ''), NULLIF(BTRIM(v.info->>'uploader'), '')) !~* '^(https?://|www\.|[a-z0-9.-]+\.[a-z]{2,}(/|$))' THEN 0 ELSE 1 END,
           v.updated_at DESC NULLS LAST, v.id
  LIMIT 1
) meta ON TRUE
LEFT JOIN videos v ON v.channel_row_id = c.id AND v.media <> 'metadata' AND v.deleted_at IS NULL
WHERE c.deleted_at IS NULL
GROUP BY c.id, meta.channel_name, meta.uploader_name, meta.uploader_id, meta.channel_id, meta.channel_url, meta.uploader_url
ORDER BY lower(COALESCE(NULLIF(BTRIM(c.uploader), ''), meta.channel_name, meta.uploader_name, '')), c.id;

-- GetCreatorChannelSnapshot fetches one channel and its UUID-linked statistics.
-- name: GetCreatorChannelSnapshot :one
SELECT c.id, COALESCE(c.creator_id::text, '')::text AS creator_id,
       COALESCE(NULLIF(BTRIM(c.uploader), ''), meta.channel_name, meta.uploader_name, '')::text AS name,
       COALESCE(NULLIF(BTRIM(c.uploader), ''), '')::text AS stored_name,
       COALESCE(meta.channel_name, '')::text AS metadata_channel_name,
       COALESCE(meta.uploader_name, '')::text AS metadata_uploader_name,
       c.platform,
       COALESCE(NULLIF(meta.uploader_id, ''), NULLIF(meta.channel_id, ''), c.identity_key)::text AS handle,
       COALESCE(NULLIF(meta.channel_url, ''), NULLIF(meta.uploader_url, ''), c.canonical_url)::text AS url,
       c.updated_at,
       COUNT(v.id)::bigint AS video_count,
       COALESCE(SUM(v.duration_seconds), 0)::bigint AS total_duration_seconds,
       COALESCE(SUM(v.file_size), 0)::bigint AS total_size_bytes
FROM channels c
LEFT JOIN LATERAL (
  SELECT NULLIF(BTRIM(v.info->>'channel'), '') AS channel_name,
         NULLIF(BTRIM(v.info->>'uploader'), '') AS uploader_name,
         NULLIF(BTRIM(v.info->>'uploader_id'), '') AS uploader_id,
         NULLIF(BTRIM(v.info->>'channel_id'), '') AS channel_id,
         NULLIF(BTRIM(v.info->>'channel_url'), '') AS channel_url,
         NULLIF(BTRIM(v.info->>'uploader_url'), '') AS uploader_url
  FROM videos v
  WHERE v.channel_row_id = c.id
    AND NULLIF(BTRIM(c.uploader), '') IS NULL
    AND v.deleted_at IS NULL
    AND (NULLIF(BTRIM(v.info->>'channel'), '') IS NOT NULL
      OR NULLIF(BTRIM(v.info->>'uploader'), '') IS NOT NULL
      OR NULLIF(BTRIM(v.info->>'uploader_id'), '') IS NOT NULL
      OR NULLIF(BTRIM(v.info->>'channel_id'), '') IS NOT NULL
      OR NULLIF(BTRIM(v.info->>'channel_url'), '') IS NOT NULL
      OR NULLIF(BTRIM(v.info->>'uploader_url'), '') IS NOT NULL)
  ORDER BY CASE WHEN COALESCE(NULLIF(BTRIM(v.info->>'channel'), ''), NULLIF(BTRIM(v.info->>'uploader'), '')) IS NOT NULL
                     AND COALESCE(NULLIF(BTRIM(v.info->>'channel'), ''), NULLIF(BTRIM(v.info->>'uploader'), '')) !~* '^([0-9]+|UC[A-Za-z0-9_-]{20,}|[0-9a-f]{32,64}|[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12})$'
                     AND COALESCE(NULLIF(BTRIM(v.info->>'channel'), ''), NULLIF(BTRIM(v.info->>'uploader'), '')) !~* '^(https?://|www\.|[a-z0-9.-]+\.[a-z]{2,}(/|$))' THEN 0 ELSE 1 END,
           v.updated_at DESC NULLS LAST, v.id
  LIMIT 1
) meta ON TRUE
LEFT JOIN videos v ON v.channel_row_id = c.id AND v.media <> 'metadata' AND v.deleted_at IS NULL
WHERE c.id = sqlc.arg(id) AND c.deleted_at IS NULL
GROUP BY c.id, meta.channel_name, meta.uploader_name, meta.uploader_id, meta.channel_id, meta.channel_url, meta.uploader_url;

-- LookupCreatorChannelsByUploader returns exact case-insensitive uploader matches.
-- name: LookupCreatorChannelsByUploader :many
SELECT c.id, COALESCE(c.creator_id::text, '')::text AS creator_id,
       COALESCE(NULLIF(BTRIM(c.uploader), ''), meta.channel_name, meta.uploader_name, '')::text AS name,
       COALESCE(NULLIF(BTRIM(c.uploader), ''), '')::text AS stored_name,
       COALESCE(meta.channel_name, '')::text AS metadata_channel_name,
       COALESCE(meta.uploader_name, '')::text AS metadata_uploader_name,
       c.platform,
       COALESCE(NULLIF(meta.uploader_id, ''), NULLIF(meta.channel_id, ''), c.identity_key)::text AS handle,
       COALESCE(NULLIF(meta.channel_url, ''), NULLIF(meta.uploader_url, ''), c.canonical_url)::text AS url,
       c.updated_at,
       COUNT(v.id)::bigint AS video_count,
       COALESCE(SUM(v.duration_seconds), 0)::bigint AS total_duration_seconds,
       COALESCE(SUM(v.file_size), 0)::bigint AS total_size_bytes
FROM channels c
LEFT JOIN LATERAL (
  SELECT NULLIF(BTRIM(v.info->>'channel'), '') AS channel_name,
         NULLIF(BTRIM(v.info->>'uploader'), '') AS uploader_name,
         NULLIF(BTRIM(v.info->>'uploader_id'), '') AS uploader_id,
         NULLIF(BTRIM(v.info->>'channel_id'), '') AS channel_id,
         NULLIF(BTRIM(v.info->>'channel_url'), '') AS channel_url,
         NULLIF(BTRIM(v.info->>'uploader_url'), '') AS uploader_url
  FROM videos v
  WHERE v.channel_row_id = c.id
    AND NULLIF(BTRIM(c.uploader), '') IS NULL
    AND v.deleted_at IS NULL
    AND (NULLIF(BTRIM(v.info->>'channel'), '') IS NOT NULL
      OR NULLIF(BTRIM(v.info->>'uploader'), '') IS NOT NULL
      OR NULLIF(BTRIM(v.info->>'uploader_id'), '') IS NOT NULL
      OR NULLIF(BTRIM(v.info->>'channel_id'), '') IS NOT NULL
      OR NULLIF(BTRIM(v.info->>'channel_url'), '') IS NOT NULL
      OR NULLIF(BTRIM(v.info->>'uploader_url'), '') IS NOT NULL)
  ORDER BY CASE WHEN COALESCE(NULLIF(BTRIM(v.info->>'channel'), ''), NULLIF(BTRIM(v.info->>'uploader'), '')) IS NOT NULL
                     AND COALESCE(NULLIF(BTRIM(v.info->>'channel'), ''), NULLIF(BTRIM(v.info->>'uploader'), '')) !~* '^([0-9]+|UC[A-Za-z0-9_-]{20,}|[0-9a-f]{32,64}|[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12})$'
                     AND COALESCE(NULLIF(BTRIM(v.info->>'channel'), ''), NULLIF(BTRIM(v.info->>'uploader'), '')) !~* '^(https?://|www\.|[a-z0-9.-]+\.[a-z]{2,}(/|$))' THEN 0 ELSE 1 END,
           v.updated_at DESC NULLS LAST, v.id
  LIMIT 1
) meta ON TRUE
LEFT JOIN videos v ON v.channel_row_id = c.id AND v.media <> 'metadata' AND v.deleted_at IS NULL
WHERE c.deleted_at IS NULL
  AND lower(btrim(COALESCE(NULLIF(BTRIM(c.uploader), ''), meta.channel_name, meta.uploader_name, ''))) = lower(btrim(sqlc.arg(name)))
GROUP BY c.id, meta.channel_name, meta.uploader_name, meta.uploader_id, meta.channel_id, meta.channel_url, meta.uploader_url ORDER BY c.id;

-- ListActiveCreatorGroups returns active creator groups with their current membership.
-- name: ListActiveCreatorGroups :many
SELECT cr.id, cr.name, cr.updated_at,
       COUNT(DISTINCT ch.id)::bigint AS channel_count,
       COUNT(v.id)::bigint AS video_count,
       COALESCE(SUM(v.duration_seconds), 0)::bigint AS total_duration_seconds,
       COALESCE(SUM(v.file_size), 0)::bigint AS total_size_bytes
FROM creators cr LEFT JOIN channels ch ON ch.creator_id = cr.id AND ch.deleted_at IS NULL
LEFT JOIN videos v ON v.channel_row_id = ch.id AND v.media <> 'metadata' AND v.deleted_at IS NULL
WHERE cr.archived_at IS NULL
GROUP BY cr.id
ORDER BY lower(cr.name), cr.id;

-- CreateCreatorGroup inserts an active creator using text-safe search output.
-- name: CreateCreatorGroup :one
INSERT INTO creators (name, notes, search)
VALUES (sqlc.arg(name), COALESCE(sqlc.narg(notes), ''), setweight(to_tsvector('simple', sqlc.arg(name)), 'A'))
RETURNING id, created_at, updated_at, name, notes, search::text AS search, archived_at;

-- LockCreatorGroupingMutation serializes all membership mutations.
-- name: LockCreatorGroupingMutation :exec
SELECT pg_advisory_xact_lock(730215);

-- GetCreatorChannelsForUpdate returns selected UUIDs with current snapshots under row locks.
-- name: GetCreatorChannelsForUpdate :many
WITH locked AS MATERIALIZED (
  SELECT * FROM channels WHERE deleted_at IS NULL AND id = ANY(sqlc.arg(ids)::uuid[]) ORDER BY id FOR UPDATE

)
SELECT c.id, COALESCE(c.creator_id::text, '')::text AS creator_id,
       COALESCE(NULLIF(BTRIM(c.uploader), ''), meta.channel_name, meta.uploader_name, '')::text AS name,
       COALESCE(NULLIF(BTRIM(c.uploader), ''), '')::text AS stored_name,
       COALESCE(meta.channel_name, '')::text AS metadata_channel_name,
       COALESCE(meta.uploader_name, '')::text AS metadata_uploader_name,
       c.platform,
       COALESCE(NULLIF(meta.uploader_id, ''), NULLIF(meta.channel_id, ''), c.identity_key)::text AS handle,
       COALESCE(NULLIF(meta.channel_url, ''), NULLIF(meta.uploader_url, ''), c.canonical_url)::text AS url,
       c.updated_at,
       v.video_count, v.total_duration_seconds, v.total_size_bytes
FROM locked c
LEFT JOIN LATERAL (
  SELECT NULLIF(BTRIM(v.info->>'channel'), '') AS channel_name,
         NULLIF(BTRIM(v.info->>'uploader'), '') AS uploader_name,
         NULLIF(BTRIM(v.info->>'uploader_id'), '') AS uploader_id,
         NULLIF(BTRIM(v.info->>'channel_id'), '') AS channel_id,
         NULLIF(BTRIM(v.info->>'channel_url'), '') AS channel_url,
         NULLIF(BTRIM(v.info->>'uploader_url'), '') AS uploader_url
  FROM videos v
  WHERE v.channel_row_id = c.id
    AND NULLIF(BTRIM(c.uploader), '') IS NULL
    AND (NULLIF(BTRIM(v.info->>'channel'), '') IS NOT NULL
      OR NULLIF(BTRIM(v.info->>'uploader'), '') IS NOT NULL
      OR NULLIF(BTRIM(v.info->>'uploader_id'), '') IS NOT NULL
      OR NULLIF(BTRIM(v.info->>'channel_id'), '') IS NOT NULL
      OR NULLIF(BTRIM(v.info->>'channel_url'), '') IS NOT NULL
      OR NULLIF(BTRIM(v.info->>'uploader_url'), '') IS NOT NULL)
  ORDER BY CASE WHEN COALESCE(NULLIF(BTRIM(v.info->>'channel'), ''), NULLIF(BTRIM(v.info->>'uploader'), '')) IS NOT NULL
                     AND COALESCE(NULLIF(BTRIM(v.info->>'channel'), ''), NULLIF(BTRIM(v.info->>'uploader'), '')) !~* '^([0-9]+|UC[A-Za-z0-9_-]{20,}|[0-9a-f]{32,64}|[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12})$'
                     AND COALESCE(NULLIF(BTRIM(v.info->>'channel'), ''), NULLIF(BTRIM(v.info->>'uploader'), '')) !~* '^(https?://|www\.|[a-z0-9.-]+\.[a-z]{2,}(/|$))' THEN 0 ELSE 1 END,
           v.updated_at DESC NULLS LAST, v.id
  LIMIT 1
) meta ON TRUE
LEFT JOIN LATERAL (
  SELECT COUNT(*)::bigint AS video_count,
         COALESCE(SUM(v.duration_seconds), 0)::bigint AS total_duration_seconds,
         COALESCE(SUM(v.file_size), 0)::bigint AS total_size_bytes
  FROM videos v WHERE v.channel_row_id = c.id AND v.media <> 'metadata'
) v ON TRUE
ORDER BY c.id;
-- GetCreatorForUpdate fetches an active group while holding a row lock.
-- name: GetCreatorForUpdate :one
SELECT cr.id, cr.created_at, cr.updated_at, cr.name, cr.notes, cr.search::text AS search, cr.archived_at FROM creators cr WHERE cr.id = sqlc.arg(id) AND cr.archived_at IS NULL FOR UPDATE;

-- AssignCreatorChannel moves one channel to a target group.
-- name: AssignCreatorChannel :exec
UPDATE channels SET creator_id = sqlc.narg(creator_id), updated_at = NOW() WHERE channels.id = sqlc.arg(id);

-- TouchCreator updates an active creator's modification timestamp.
-- name: TouchCreator :exec
UPDATE creators SET updated_at = NOW() WHERE id = sqlc.arg(id) AND archived_at IS NULL;

-- NormalizeCreator updates an active creator after membership changes.
-- name: NormalizeCreator :exec
UPDATE creators SET updated_at = NOW() WHERE creators.id = sqlc.arg(id) AND archived_at IS NULL;

-- ArchiveCreator clears memberships and archives the group without deleting references.
-- name: ArchiveCreator :exec
WITH cleared AS (
 UPDATE channels SET creator_id = NULL, updated_at = NOW() WHERE creator_id = sqlc.arg(id)
)
UPDATE creators SET archived_at = COALESCE(archived_at, NOW()), updated_at = NOW() WHERE creators.id = sqlc.arg(id);

-- RenameCreator updates a name and its search vector with optimistic freshness.
-- name: RenameCreator :execrows
UPDATE creators SET name = sqlc.arg(name),
 search = setweight(to_tsvector('simple', sqlc.arg(name)), 'A'), updated_at = NOW()
WHERE id = sqlc.arg(id) AND archived_at IS NULL AND updated_at = sqlc.arg(expected_updated_at);

-- CaptureCreatorGroupingReset stores full state exactly once for the fixed operation key.
-- name: CaptureCreatorGroupingReset :one
INSERT INTO creator_grouping_reset_snapshots
(operation_key, channels, creators, suggestions, channel_count, creator_count, suggestion_count)
SELECT sqlc.arg(operation_key),
       COALESCE((SELECT jsonb_agg(to_jsonb(c) ORDER BY c.id) FROM channels c), '[]'::jsonb),
       COALESCE((SELECT jsonb_agg(to_jsonb(c) ORDER BY c.id) FROM creators c), '[]'::jsonb),
       COALESCE((SELECT jsonb_agg(jsonb_build_object('suggestion', to_jsonb(s), 'members', COALESCE(m.members, '[]'::jsonb)) ORDER BY s.id)
                 FROM creator_suggestions s LEFT JOIN LATERAL
                   (SELECT jsonb_agg(to_jsonb(sm) ORDER BY sm.channel_id) AS members FROM creator_suggestion_members sm WHERE sm.suggestion_id=s.id) m ON TRUE), '[]'::jsonb),
       (SELECT COUNT(*)::bigint FROM channels),
       (SELECT COUNT(*)::bigint FROM creators),
       (SELECT COUNT(*)::bigint FROM creator_suggestions)
ON CONFLICT (operation_key) DO NOTHING
RETURNING id, channel_count, creator_count, suggestion_count;

-- GetCreatorGroupingReset fetches a prior fixed-key reset snapshot.
-- name: GetCreatorGroupingReset :one
SELECT id, channel_count, creator_count, suggestion_count
FROM creator_grouping_reset_snapshots WHERE operation_key = sqlc.arg(operation_key);

-- ResetCreatorGroupingChannels clears all channel group membership.
-- name: ResetCreatorGroupingChannels :exec
UPDATE channels SET creator_id = NULL, updated_at = NOW();

-- ResetCreatorGroupingCreators archives all creator rows.
-- name: ResetCreatorGroupingCreators :exec
UPDATE creators SET archived_at = COALESCE(archived_at, NOW()), updated_at = NOW();

-- ResetCreatorGroupingSuggestions retires pending suggestions.
-- name: ResetCreatorGroupingSuggestions :exec
UPDATE creator_suggestions SET status = 'dismissed', updated_at = NOW() WHERE status = 'pending';





-- ListVideosByChannelID lists playable archive rows for one channel UUID.
-- name: ListVideosByChannelID :many
SELECT
    v.id, v.created_at, v.title, v.uploader, v.media, v.format,
    v.upload_date, v.duration_seconds, v.view_count, v.like_count,
    v.comment_count, v.thumb_gradient_start, v.thumb_gradient_end,
    v.thumb_gradient_angle,
    COALESCE(u.user_name, 'unknown')::text AS archived_by_username,
    COALESCE((SELECT COUNT(*) FROM clips c WHERE c.video_id = v.id), 0)::bigint AS clip_count,
    COALESCE((SELECT COUNT(*) FROM markers m WHERE m.video_id = v.id), 0)::bigint AS marker_count
FROM videos v
LEFT JOIN users u ON u.id = v.archived_by
WHERE v.deleted_at IS NULL AND v.channel_row_id = sqlc.arg(channel_row_id)
  AND v.media <> 'metadata'
  AND v.deleted_at IS NULL
  AND EXISTS (SELECT 1 FROM channels ch WHERE ch.id=v.channel_row_id AND ch.deleted_at IS NULL)
  AND (sqlc.narg('tenant_id')::uuid IS NULL OR v.tenant_id = sqlc.narg('tenant_id'))
ORDER BY v.upload_date DESC NULLS LAST, v.created_at DESC
LIMIT sqlc.arg(page_limit);




-- GetChannelProtectionByID returns the protection state for one channel UUID.
-- name: GetChannelProtectionByID :one
SELECT protected FROM channels WHERE id = sqlc.arg(channel_row_id);

-- SetChannelProtectedByID updates channel protection by channel UUID.
-- name: SetChannelProtectedByID :execrows
UPDATE channels SET protected = sqlc.arg(protected), updated_at = NOW()
WHERE id = sqlc.arg(channel_row_id);
