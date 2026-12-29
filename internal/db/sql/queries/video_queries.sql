-- InsertVideo inserts a video row.
-- name: InsertVideo :one
INSERT INTO videos (
    id,
    src,
    archived_by,
    title,
    thumb_gradient_start,
    thumb_gradient_end,
    thumb_gradient_angle,
    description,
    tags,
    uploader,
    uploader_id,
    channel_id,
    upload_date,
    duration_seconds,
    view_count,
    like_count,
    info,
    comments,
    video_path,
    thumbnail_path,
    file_hash,
    file_size,
    probe_data,
    search,
    media,
    tenant_id
)
VALUES (
    sqlc.arg(id),
    sqlc.arg(src),
    sqlc.arg(archived_by),
    sqlc.arg(title),
    sqlc.narg('thumb_gradient_start'),
    sqlc.narg('thumb_gradient_end'),
    sqlc.narg('thumb_gradient_angle'),
    sqlc.arg(description),
    sqlc.arg(tags),
    sqlc.arg(uploader),
    sqlc.narg('uploader_id'),
    sqlc.narg('channel_id'),
    CASE
        WHEN (sqlc.narg('upload_date')::text) IS NULL OR btrim(sqlc.narg('upload_date')::text) = '' THEN NULL
        WHEN (sqlc.narg('upload_date')::text) ~ '^[0-9]{8}$' THEN to_date(sqlc.narg('upload_date')::text, 'YYYYMMDD')
        ELSE (sqlc.narg('upload_date')::text)::date
    END,
    sqlc.narg('duration_seconds'),
    sqlc.narg('view_count'),
    sqlc.narg('like_count'),
    sqlc.arg(info),
    sqlc.arg(comments),
    sqlc.arg(video_path),
    sqlc.arg(thumbnail_path),
    sqlc.arg(file_hash),
    sqlc.arg(file_size),
    sqlc.arg(probe_data),
    video_search_vector(
        sqlc.arg(title),
        sqlc.arg(uploader),
        sqlc.arg(tags)::text[],
        sqlc.arg(description)
    ),
    COALESCE(NULLIF(btrim(sqlc.arg(media)), ''), 'file'),
    COALESCE(sqlc.narg('tenant_id')::uuid, '00000000-0000-0000-0000-000000000000'::uuid)
)
ON CONFLICT (tenant_id, src)
DO UPDATE SET
    updated_at = NOW(),
    title = EXCLUDED.title,
    thumb_gradient_start = COALESCE(EXCLUDED.thumb_gradient_start, videos.thumb_gradient_start),
    thumb_gradient_end = COALESCE(EXCLUDED.thumb_gradient_end, videos.thumb_gradient_end),
    thumb_gradient_angle = COALESCE(EXCLUDED.thumb_gradient_angle, videos.thumb_gradient_angle),
    description = EXCLUDED.description,
    tags = EXCLUDED.tags,
    uploader = EXCLUDED.uploader,
    uploader_id = EXCLUDED.uploader_id,
    channel_id = EXCLUDED.channel_id,
    upload_date = EXCLUDED.upload_date,
    duration_seconds = EXCLUDED.duration_seconds,
    view_count = EXCLUDED.view_count,
    like_count = EXCLUDED.like_count,
    info = EXCLUDED.info,
    comments = EXCLUDED.comments,
    video_path = COALESCE(EXCLUDED.video_path, videos.video_path),
    thumbnail_path = COALESCE(EXCLUDED.thumbnail_path, videos.thumbnail_path),
    file_hash = COALESCE(EXCLUDED.file_hash, videos.file_hash),
    file_size = COALESCE(EXCLUDED.file_size, videos.file_size),
    probe_data = COALESCE(EXCLUDED.probe_data, videos.probe_data),
    media = CASE
        WHEN videos.media = 'file' OR EXCLUDED.media = 'file' THEN 'file'
        ELSE COALESCE(NULLIF(EXCLUDED.media, ''), videos.media)
    END,
    search = EXCLUDED.search
RETURNING *;

-- SelectVideoBySrc returns a video by src and tenant.
-- name: SelectVideoBySrc :one
SELECT *
FROM videos
WHERE src = sqlc.arg(src)
  AND tenant_id = sqlc.arg(tenant_id);

-- GetVideoByIDAndTenant returns a video by id scoped to one tenant.
-- name: GetVideoByIDAndTenant :one
SELECT *
FROM videos
WHERE id = sqlc.arg(id)
  AND tenant_id = sqlc.arg(tenant_id);

-- GetVideoPreviewMetadata returns only the video fields needed to authorize
-- and resolve a cached face preview. Keep the tenant-scoped variant separate
-- so request authorization never needs to fetch large info/comments columns.
-- name: GetVideoPreviewMetadata :one
SELECT id, video_path, duration_seconds
FROM videos
WHERE id = sqlc.arg(id) AND deleted_at IS NULL;

-- name: GetVideoPreviewMetadataByTenant :one
SELECT id, video_path, duration_seconds
FROM videos
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id) AND deleted_at IS NULL;

-- FilterExistingVideoIDs returns, from the given candidate ids, the subset that
-- already exist as videos. Used to skip re-downloading already-archived videos
-- when expanding a playlist/channel (video ids are deterministic UUIDv5s).
-- name: FilterExistingVideoIDs :many
SELECT id
FROM videos
WHERE id = ANY(sqlc.arg(ids)::uuid[]);

-- ClaimVideosForCommentCatchup atomically claims up to batch_size videos that
-- have no comments (and weren't checked in the last 30 days), marking
-- comments_checked_at so other downloader replicas skip them. The downloader
-- then re-fetches comments via yt-dlp for each. FOR UPDATE SKIP LOCKED prevents
-- cross-replica double-claims; newest videos first.
-- name: ClaimVideosForCommentCatchup :many
UPDATE videos
SET comments_checked_at = NOW()
WHERE id IN (
    SELECT v.id
    FROM videos v
    WHERE v.src IS NOT NULL AND btrim(v.src) <> ''
      AND (v.comments_checked_at IS NULL OR v.comments_checked_at < NOW() - INTERVAL '30 days')
      AND NOT EXISTS (SELECT 1 FROM video_comments c WHERE c.video_id = v.id)
    ORDER BY v.created_at DESC
    LIMIT sqlc.arg(batch_size)::int
    FOR UPDATE SKIP LOCKED
)
RETURNING id, src, archived_by;

-- DeleteVideo deletes a video by ID (cascades to related records).
-- name: DeleteVideo :exec
DELETE FROM videos
WHERE id = $1;

-- ClearVideoFromJobs sets video_id to NULL for download and ingest jobs
-- referencing this video. ingest_jobs.video_id has no ON DELETE action, so a
-- library delete fails and the UI counts the failure as skipped.
-- name: ClearVideoFromJobs :exec
WITH cleared_downloads AS (
    UPDATE download_jobs
    SET video_id = NULL,
        updated_at = NOW()
    WHERE download_jobs.video_id = $1
    RETURNING id
)
UPDATE ingest_jobs
SET video_id = NULL,
    updated_at = NOW()
WHERE ingest_jobs.video_id = $1;

-- CountVideosWithVideoPath returns count of videos that have a video_path.
-- name: CountVideosWithVideoPath :one
SELECT COUNT(*)
FROM videos
WHERE video_path IS NOT NULL AND btrim(video_path) <> '';

-- ListVideosForAssetCatchup returns videos that are missing one or more generated assets.
-- Videos with recent errors are backed off exponentially based on _error_count.
-- name: ListVideosForAssetCatchup :many
SELECT id::text, video_path, thumbnail_path, file_hash, duration_seconds, assets_status
FROM videos
WHERE deleted_at IS NULL
AND ingest_open = false
-- Publication intentionally precedes the full archive hash. Let the ingest
-- owner finish it before catch-up tries to hash the same large file again.
AND NOT EXISTS (
    SELECT 1 FROM ingest_jobs ij JOIN download_jobs dj ON dj.id = ij.download_job_id
    WHERE dj.video_id = videos.id AND ij.status IN ('queued','processing')
      AND COALESCE(ij.asset_scope,'') = ''
)
AND video_path IS NOT NULL AND btrim(video_path) <> ''
AND video_path NOT LIKE 'org/%'
AND (
    -- Not yet a browser-playable .mp4 — needs normalization (remux/transcode).
    lower(video_path) NOT LIKE '%.mp4'
    OR assets_status = '{}'::jsonb
    OR NOT (assets_status ?& array['thumbnail','preview','waveform','file_hash','seek','faststart','captions_clean'])
    OR assets_status @> '{"thumbnail": false}'::jsonb
    OR assets_status @> '{"preview": false}'::jsonb
    OR assets_status @> '{"waveform": false}'::jsonb
    OR assets_status @> '{"file_hash": false}'::jsonb
    OR assets_status @> '{"seek": false}'::jsonb
    OR assets_status @> '{"faststart": false}'::jsonb
    OR assets_status @> '{"captions_clean": false}'::jsonb
    OR (assets_status @> '{"_word_timing_pending": true}'::jsonb
        AND NOT COALESCE(automation_hold->'kinds' ?| ARRAY['all','transcribe'], false))
    -- A completed canonical publish may still have a retained live-capture
    -- receipt whose bounded compaction attempt must be retried.
    OR (
        assets_status->'_segment_capture'->>'state' = 'pending'
        AND COALESCE((assets_status->'_segment_capture'->>'retry_at')::timestamptz, NOW()) <= NOW()
    )
    OR (
        assets_status->'_segment_capture'->>'state' = 'complete'
        AND file_hash IS NOT NULL
        AND (
            assets_status->'_segment_capture'->>'canonical_path' IS DISTINCT FROM video_path
            OR assets_status->'_segment_capture'->'canonical'->>'sha256' IS DISTINCT FROM file_hash
        )
    )
)
AND (
    -- Compaction retries have their own short backoff and must not be held
    -- behind unrelated generated-asset error backoff.
    (
        assets_status->'_segment_capture'->>'state' = 'pending'
        AND COALESCE((assets_status->'_segment_capture'->>'retry_at')::timestamptz, NOW()) <= NOW()
    )
    OR
    -- No errors yet, or backoff period has elapsed.
    -- Backoff: 2^error_count minutes (1=2m, 2=4m, 3=8m, ... 10+=~17h cap).
    NOT (assets_status ? '_error_count')
    OR (assets_status->>'_error_count')::int < 1
    OR (
        assets_status ? '_last_error_at'
        AND (assets_status->>'_last_error_at')::timestamptz
            + (LEAST(POWER(2, LEAST((assets_status->>'_error_count')::int, 10)), 1024) || ' minutes')::interval
            < NOW()
    )
)
ORDER BY
  CASE WHEN
    EXISTS (SELECT 1 FROM effective_video_shows evs WHERE evs.video_id=videos.id AND evs.show_creator_id = ANY(sqlc.arg(priority_creator_ids)::uuid[]))
  THEN 0 ELSE 1 END,
  updated_at ASC
LIMIT sqlc.arg(row_limit);

-- ListVideosMissingVideoPath returns videos whose video_path is unset, for
-- disk-discovery recovery of ingests that never completed (file on disk, no path).
-- name: ListVideosMissingVideoPath :many
SELECT id::text AS id
FROM videos
WHERE (video_path IS NULL OR btrim(video_path) = '')
  AND media <> 'metadata'
ORDER BY updated_at ASC
LIMIT $1;

-- ListVideosWithAssetErrors returns videos that have recorded asset generation errors.
-- name: ListVideosWithAssetErrors :many
SELECT id::text, title, video_path, assets_status, updated_at
FROM videos
WHERE video_path IS NOT NULL AND btrim(video_path) <> ''
AND assets_status ? '_error_count'
AND (assets_status->>'_error_count')::int > 0
ORDER BY (assets_status->>'_last_error_at')::timestamptz DESC NULLS LAST
LIMIT $1;

-- CountVideosWithAssetErrors returns the number of videos with asset generation errors.
-- name: CountVideosWithAssetErrors :one
SELECT COUNT(*)
FROM videos
WHERE video_path IS NOT NULL AND btrim(video_path) <> ''
AND assets_status ? '_error_count'
AND (assets_status->>'_error_count')::int > 0;

-- ClearVideoAssetErrors resets error tracking for a single video so catchup retries it.
-- name: ClearVideoAssetErrors :exec
UPDATE videos
SET assets_status = assets_status - '_error_count' - '_last_error_at' - '_errors',
    updated_at = NOW()
WHERE id = sqlc.arg(id);

-- ClearAllVideoAssetErrors resets error tracking for all videos so catchup retries them.
-- name: ClearAllVideoAssetErrors :exec
UPDATE videos
SET assets_status = assets_status - '_error_count' - '_last_error_at' - '_errors',
    updated_at = NOW()
WHERE assets_status ? '_error_count'
AND (assets_status->>'_error_count')::int > 0;

-- MarkEpisodeReadyEligible marks a successful completed media ingest, never a
-- partial stop-and-keep capture, as eligible for the one episode.ready event.
-- name: MarkEpisodeReadyEligible :execrows
UPDATE videos v
SET episode_ready_eligible_at = COALESCE(v.episode_ready_eligible_at, NOW())
WHERE v.id = sqlc.arg(id)
  AND v.video_path IS NOT NULL AND btrim(v.video_path) <> ''
  AND v.media = 'file'
  AND EXISTS (
      SELECT 1 FROM download_jobs dj
      CROSS JOIN episode_ready_settings s
      WHERE dj.video_id = v.id AND dj.status = 'succeeded' AND NOT dj.finish_partial
        AND dj.finished_at >= s.eligible_after
  );

-- GetEpisodeReadySource returns the archive lifecycle and public payload fields.
-- name: GetEpisodeReadySource :one
SELECT id, title, uploader, duration_seconds, src, video_path, ingest_open,
       episode_ready_eligible_at
FROM videos
WHERE id = sqlc.arg(id) AND deleted_at IS NULL
FOR UPDATE;

-- ListPendingEpisodeReadyVideos is a bounded retry sweep for event/outbox
-- failures after the archive and transcript are already durable.
-- name: ListPendingEpisodeReadyVideos :many
WITH settings AS MATERIALIZED (
  SELECT eligible_after, retry_after_id
  FROM episode_ready_settings
  WHERE singleton
), candidate_ids AS MATERIALIZED (
  SELECT v.id
  FROM videos v
  CROSS JOIN settings s
  WHERE v.episode_ready_eligible_at IS NOT NULL
    AND (s.retry_after_id IS NULL OR v.id > s.retry_after_id)

  UNION

  SELECT dj.video_id
  FROM download_jobs dj
  CROSS JOIN settings s
  WHERE dj.status = 'succeeded'
    AND NOT dj.finish_partial
    AND dj.finished_at >= s.eligible_after
    AND dj.video_id IS NOT NULL
    AND (s.retry_after_id IS NULL OR dj.video_id > s.retry_after_id)
), pending AS MATERIALIZED (
  -- Exclude delivered episodes before decompressing any transcript JSON.
  -- Both candidate branches have already applied the retry cursor.
  SELECT v.id
  FROM videos v
  JOIN candidate_ids c ON c.id = v.id
  WHERE v.ingest_open = FALSE AND v.deleted_at IS NULL
    AND v.video_path IS NOT NULL AND btrim(v.video_path) <> ''
    AND v.media = 'file'
    AND v.transcript_coverage >= 0.95
    AND NOT EXISTS (SELECT 1 FROM domain_events e WHERE e.video_id=v.id AND e.type='episode.ready')
)
SELECT v.id
FROM pending v
WHERE EXISTS (
      SELECT 1 FROM video_transcripts vt
      WHERE vt.video_id=v.id AND vt.lang::text NOT LIKE '%-x-ytauto'
        AND jsonb_path_exists(vt.cues, '$[*].words[*]')
  )
ORDER BY v.id
LIMIT sqlc.arg(row_limit);

-- GetEpisodeReadyRetryCursor returns the bounded sweep cursor.
-- name: GetEpisodeReadyRetryCursor :one
SELECT retry_after_id FROM episode_ready_settings WHERE singleton;

-- SetEpisodeReadyRetryCursor advances the bounded retry sweep.
-- name: SetEpisodeReadyRetryCursor :exec
UPDATE episode_ready_settings SET retry_after_id = sqlc.narg(retry_after_id) WHERE singleton;

-- UpdateVideoPath updates the video_path for a video.
-- PublishVideoMedia makes a completed file available before derived asset work.
-- name: PublishVideoMedia :execrows
UPDATE videos SET video_path=sqlc.arg(video_path), media='file',
 thumbnail_path=COALESCE(sqlc.narg(thumbnail_path),thumbnail_path),
 file_hash=COALESCE(sqlc.narg(file_hash),file_hash),
 file_size=sqlc.arg(file_size), updated_at=NOW()
WHERE id=sqlc.arg(id);

-- name: UpdateVideoPath :exec
UPDATE videos
SET video_path = sqlc.arg(video_path),
    updated_at = NOW()
WHERE id = sqlc.arg(id);

-- UpdateVideoThumbnailPath updates the thumbnail_path for a video.
-- name: UpdateVideoThumbnailPath :exec
UPDATE videos
SET thumbnail_path = sqlc.arg(thumbnail_path),
    updated_at = NOW()
WHERE id = sqlc.arg(id) AND thumbnail_path IS DISTINCT FROM sqlc.arg(thumbnail_path);

-- UpdateVideoFileHashAndSize updates file_hash + file_size for a video.
-- name: UpdateVideoFileHashAndSize :exec
UPDATE videos
SET file_hash = sqlc.arg(file_hash),
    file_size = sqlc.arg(file_size),
    updated_at = NOW()
WHERE id = sqlc.arg(id);

-- UpdateVideoProbeData stores ffprobe data for a video.
-- name: UpdateVideoProbeData :exec
UPDATE videos
SET probe_data = sqlc.arg(probe_data),
    updated_at = NOW()
WHERE id = sqlc.arg(id);

-- ListVideosNeedingProbe returns videos with a video_path but no probe_data, for backfill.
-- name: ListVideosNeedingProbe :many
SELECT id, video_path
FROM videos
WHERE video_path IS NOT NULL AND btrim(video_path) <> ''
  AND probe_data IS NULL
ORDER BY created_at DESC
LIMIT sqlc.arg(max_count);

-- UpdateVideoAssetsStatus merges asset status flags into videos.assets_status.
-- name: UpdateVideoAssetsStatus :exec
UPDATE videos
SET assets_status = COALESCE(assets_status, '{}'::jsonb) || sqlc.arg(assets_status)::asset_status_map,
    updated_at = NOW()
WHERE id = sqlc.arg(id);

-- ClaimVideosForMetadataRefresh atomically claims up to batch_size videos whose
-- metadata is stale (never refreshed, or older than 7 days), marking
-- metadata_refreshed_at so other downloader replicas skip them. Recent legacy
-- Kick captures with a saved broadcast UUID get a bounded 30-minute retry
-- window during their first 7 days. Followed-channel videos are claimed first.
-- Only http(s) sources are claimed. upload://, file://, and stream:// are local.
-- FOR UPDATE SKIP LOCKED prevents cross-replica double-claims.
-- name: ClaimVideosForMetadataRefresh :many
UPDATE videos SET metadata_refreshed_at = NOW()
WHERE id IN (
    SELECT v.id FROM videos v
    WHERE v.src IS NOT NULL AND btrim(v.src) <> ''
      AND v.src ~* '^https?://'
      AND (
        v.metadata_refreshed_at IS NULL
        OR v.metadata_refreshed_at < NOW() - INTERVAL '7 days'
        OR (
          v.created_at >= NOW() - INTERVAL '7 days'
          AND v.src ~* '^https?://(www\.)?kick\.com/livestreams/[^/?#]+/?$'
          AND v.info->>'rewind_capture_id' ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
          AND (v.metadata_refreshed_at IS NULL
               OR v.metadata_refreshed_at < NOW() - INTERVAL '30 minutes')
        )
      )
    ORDER BY
      CASE WHEN v.created_at >= NOW() - INTERVAL '7 days'
                 AND v.src ~* '^https?://(www\.)?kick\.com/livestreams/[^/?#]+/?$'
                 AND v.info->>'rewind_capture_id' ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
           THEN 0 ELSE 1 END,
      CASE WHEN EXISTS (
        SELECT 1 FROM watched_channels wc
        WHERE wc.channel_id = v.channel_row_id AND wc.enabled
      ) THEN 0 ELSE 1 END,
      v.metadata_refreshed_at NULLS FIRST,
      v.created_at DESC
    LIMIT sqlc.arg(batch_size)::int
    FOR UPDATE SKIP LOCKED
)
RETURNING id, src, archived_by, title, description, uploader, tags, channel_row_id, duration_seconds, info;

-- UpdateKickLiveVideoSrc promotes one captured Kick broadcast only while its
-- original legacy source URL is still present.
-- name: UpdateKickLiveVideoSrc :execrows
UPDATE videos SET src = sqlc.arg(new_src), updated_at = NOW()
WHERE id = sqlc.arg(id) AND src = sqlc.arg(old_src);

-- ListKickIdentityCandidates returns Kick library rows so a later public VOD
-- can attach to the finished capture of the same broadcast.
-- name: ListKickIdentityCandidates :many
SELECT v.id, v.src, v.media, v.duration_seconds, v.playable_through, v.ingest_open, v.video_path, v.info
FROM videos v
WHERE v.tenant_id = sqlc.arg(tenant_id)
  AND v.deleted_at IS NULL
  AND v.src <> sqlc.arg(target_src)
  AND v.media = 'file' AND NOT v.ingest_open
  AND v.duration_seconds > 0 AND v.video_path IS NOT NULL AND v.video_path <> ''
  AND (
    v.src ILIKE '%kick.com/%'
    OR COALESCE(v.info->>'extractor', '') ILIKE 'kick%'
    OR COALESCE(v.info->>'extractor_key', '') ILIKE 'kick%'
  )
UNION ALL
-- A row already owning the target URL can block retargeting even if its
-- media is unfinished. Keep it for the caller's URL conflict handling.
SELECT v.id, v.src, v.media, v.duration_seconds, v.playable_through, v.ingest_open, v.video_path, v.info
FROM videos v
WHERE v.tenant_id = sqlc.arg(tenant_id)
  AND v.deleted_at IS NULL
  AND v.src = sqlc.arg(target_src);

-- RetargetKickCapture points a finished capture at the public VOD URL.
-- rewind_capture_url keeps the previous source. is_live is cleared.
-- The caller must move any other row off new_src first.
-- name: RetargetKickCapture :execrows
UPDATE videos
SET src = sqlc.arg(new_src),
    info = CASE
      WHEN btrim(sqlc.arg(ivs_key)::text) = '' THEN
        jsonb_set(
          jsonb_set(
            jsonb_set(COALESCE(info, '{}'::jsonb), '{rewind_capture_url}', to_jsonb(src), true),
            '{is_live}', 'false'::jsonb, true
          ),
          '{live_status}', to_jsonb('was_live'::text), true
        )
      ELSE
        jsonb_set(
          jsonb_set(
            jsonb_set(
              jsonb_set(COALESCE(info, '{}'::jsonb), '{rewind_capture_url}', to_jsonb(src), true),
              '{is_live}', 'false'::jsonb, true
            ),
            '{live_status}', to_jsonb('was_live'::text), true
          ),
          '{rewind_ivs_key}', to_jsonb(btrim(sqlc.arg(ivs_key)::text)), true
        )
    END,
    updated_at = NOW()
WHERE id = sqlc.arg(id) AND src = sqlc.arg(old_src);

-- RefreshVideoMetadata updates skip-download fields (title, description, tags,
-- view/like counts, info JSON, search vector) without touching media paths.
-- name: RefreshVideoMetadata :exec
UPDATE videos SET
    title = sqlc.arg(title),
    description = sqlc.arg(description),
    tags = sqlc.arg(tags),
    view_count = sqlc.narg(view_count),
    like_count = sqlc.narg(like_count),
    info = sqlc.arg(info),
    search = video_search_vector(sqlc.arg(title), sqlc.arg(uploader), sqlc.arg(tags)::text[], sqlc.arg(description)),
    metadata_refreshed_at = NOW(),
    comments_checked_at = NOW(),
    updated_at = NOW()
WHERE id = sqlc.arg(id);

-- SetVideoPlayable records seconds of the faststart MP4 safe to seek while
-- the download is still open. It does not write duration_seconds.
-- name: SetVideoPlayable :exec
UPDATE videos
SET playable_through = sqlc.arg(through)::double precision,
    video_path = sqlc.arg(path)::text,
    media = 'file',
    updated_at = NOW()
WHERE id = sqlc.arg(id)
  AND ingest_open = true;

-- A later VOD can replace the playable prefix of a closed live recording.
-- Only publish the measured bound if this exact media file is still current.
-- name: UpdateRecoveredVideoPlayback :execrows
UPDATE videos
SET playable_through = sqlc.arg(measured_seconds)::double precision,
    duration_seconds = round(sqlc.arg(measured_seconds)::double precision)::integer,
    updated_at = now()
WHERE id = sqlc.arg(id) AND NOT ingest_open AND deleted_at IS NULL
  AND playable_through IS NOT NULL
  AND video_path = sqlc.arg(expected_path)::text
  AND file_hash = sqlc.arg(expected_hash)::text
  AND sqlc.arg(measured_seconds)::double precision BETWEEN 0.5 AND 2147483647
  AND btrim(sqlc.arg(expected_hash)::text) <> ''
  AND btrim(sqlc.arg(expected_path)::text) <> '';

-- OpenVideoIngest marks a download in progress and clears duration_seconds so
-- a partial probe cannot latch transcript readiness.
-- name: OpenVideoIngest :exec
UPDATE videos
SET ingest_open = true,
    duration_seconds = NULL,
    updated_at = NOW()
WHERE id = sqlc.arg(id);

-- CloseVideoIngest stores the finished length and closes the download.
-- A NULL duration closes a failed/unknown capture without inventing a length.
-- name: CloseVideoIngest :exec
UPDATE videos
SET duration_seconds = sqlc.narg(duration_seconds)::integer,
    playable_through = CASE WHEN sqlc.narg(duration_seconds)::integer IS NULL
                            THEN playable_through
                            ELSE sqlc.narg(duration_seconds)::integer::double precision END,
    ingest_open = false,
    updated_at = NOW()
WHERE id = sqlc.arg(id);

-- A completed download can still have an ingest worker remuxing its DVR.
-- The timestamp and path are returned for optimistic concurrency during probing.
-- name: ListStaleOpenCaptureVideos :many
SELECT v.id, v.video_path, v.updated_at
FROM videos v
WHERE v.ingest_open = true
  AND v.updated_at < NOW() - INTERVAL '5 minutes'
  AND NOT EXISTS (
    SELECT 1 FROM download_jobs dj
    WHERE dj.video_id = v.id AND dj.status = 'processing'
  )
  AND NOT EXISTS (
    SELECT 1 FROM ingest_jobs ij JOIN download_jobs dj ON dj.id = ij.download_job_id
    WHERE dj.video_id = v.id AND ij.status IN ('queued', 'processing')
      AND COALESCE(ij.asset_scope, '') = ''
  )
ORDER BY v.updated_at ASC
LIMIT 100;

-- CloseStaleOpenCaptureVideo closes only the row version that was probed and
-- rechecks download ownership to avoid racing a new capture owner.
-- name: CloseStaleOpenCaptureVideo :execrows
UPDATE videos v
SET duration_seconds = sqlc.narg(duration_seconds)::integer,
    playable_through = CASE WHEN sqlc.narg(duration_seconds)::integer IS NULL
                            THEN v.playable_through
                            ELSE sqlc.narg(duration_seconds)::integer::double precision END,
    ingest_open = false,
    updated_at = NOW()
WHERE v.id = sqlc.arg(id)
  AND v.updated_at = sqlc.arg(expected_updated_at)
  AND v.video_path IS NOT DISTINCT FROM sqlc.narg(expected_video_path)::text
  AND v.ingest_open = true
  AND NOT EXISTS (
    SELECT 1 FROM download_jobs dj
    WHERE dj.video_id = v.id AND dj.status = 'processing'
  )
  AND NOT EXISTS (
    SELECT 1 FROM ingest_jobs ij JOIN download_jobs dj ON dj.id = ij.download_job_id
    WHERE dj.video_id = v.id AND ij.status IN ('queued', 'processing')
      AND COALESCE(ij.asset_scope, '') = ''
  );
