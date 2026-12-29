-- name: ListDownloadJobStages :many
SELECT asset_scope, status, last_error
FROM (
    SELECT DISTINCT ON (asset_scope) asset_scope, status, last_error, created_at
    FROM ingest_jobs
    WHERE download_job_id = sqlc.arg(download_job_id)
      AND (asset_scope IS NULL OR asset_scope = 'all')
    ORDER BY asset_scope, created_at DESC, id DESC
) stages
ORDER BY asset_scope NULLS FIRST;

-- GetActiveAssetJobsForVideo returns active (queued/processing) ingest jobs
-- for a given video, including both normal post-ingest and regen jobs.
-- asset_scope is NULL or 'all' for all derived assets, or one of thumbnail/preview/seek/waveform.
-- name: GetActiveAssetJobsForVideo :many
SELECT ij.id AS ingest_job_id,
       ij.asset_scope,
       ij.status
FROM ingest_jobs ij
JOIN download_jobs dj ON dj.id = ij.download_job_id
WHERE dj.video_id = sqlc.arg(video_id)
  AND ij.status IN ('queued', 'processing');

-- ListIngestJobsForVideo returns every ingest row for a video, newest first.
-- pool is asset when the row is claimed by the asset worker, otherwise ingest.
-- name: ListIngestJobsForVideo :many
SELECT ij.id,
       ij.asset_scope,
       ij.status,
       ij.attempts,
       ij.last_error,
       ij.created_at,
       ij.updated_at,
       ij.started_at,
       ij.finished_at,
       ij.progress,
       dj.spool_dir,
       dj.info_json_path,
       CASE
         WHEN (ij.asset_scope IS NOT NULL AND btrim(ij.asset_scope) <> '')
           OR (
             (dj.spool_dir IS NULL OR btrim(dj.spool_dir) = '')
             AND (dj.info_json_path IS NULL OR btrim(dj.info_json_path) = '')
           )
         THEN 'asset'
         ELSE 'ingest'
       END AS pool
FROM ingest_jobs ij
JOIN download_jobs dj ON dj.id = ij.download_job_id
WHERE dj.video_id = sqlc.arg(video_id)
ORDER BY ij.created_at DESC;

-- CountAssetJobsAhead counts queued asset jobs DequeueIngestJob would claim
-- before id. Seek stays last. Priority-show videos stay first.
-- name: CountAssetJobsAhead :one
WITH target AS (
    SELECT ij.id,
           ij.created_at,
           CASE WHEN btrim(coalesce(ij.asset_scope, '')) = 'seek' THEN 1 ELSE 0 END AS seek_rank,
           CASE WHEN EXISTS (SELECT 1 FROM effective_video_shows evs WHERE evs.video_id=v.id AND evs.show_creator_id = ANY(sqlc.arg(priority_creator_ids)::uuid[]))
                THEN 0 ELSE 1 END AS priority_rank
    FROM ingest_jobs ij
    JOIN download_jobs dj ON dj.id = ij.download_job_id
    LEFT JOIN videos v ON v.id = dj.video_id
    LEFT JOIN channels ch ON ch.id = v.channel_row_id
    WHERE ij.id = sqlc.arg(id)
)
SELECT COUNT(*)::int AS ahead
FROM ingest_jobs ij
JOIN download_jobs dj ON dj.id = ij.download_job_id
LEFT JOIN videos v ON v.id = dj.video_id
LEFT JOIN channels ch ON ch.id = v.channel_row_id
CROSS JOIN target t
WHERE ij.status = 'queued'
  AND ij.attempts < 5
  AND ij.id <> t.id
  AND NOT COALESCE(v.ingest_open,false)
  AND (
        (
          (dj.info_json_path IS NULL OR btrim(dj.info_json_path) = '')
          AND (dj.spool_dir IS NULL OR btrim(dj.spool_dir) = '')
        )
        OR (ij.asset_scope IS NOT NULL AND btrim(ij.asset_scope) <> '')
      )
  AND (
        (CASE WHEN btrim(coalesce(ij.asset_scope, '')) = 'seek' THEN 1 ELSE 0 END) < t.seek_rank
        OR (
          (CASE WHEN btrim(coalesce(ij.asset_scope, '')) = 'seek' THEN 1 ELSE 0 END) = t.seek_rank
          AND (CASE WHEN EXISTS (SELECT 1 FROM effective_video_shows evs WHERE evs.video_id=v.id AND evs.show_creator_id = ANY(sqlc.arg(priority_creator_ids)::uuid[]))
                    THEN 0 ELSE 1 END) < t.priority_rank
        )
        OR (
          (CASE WHEN btrim(coalesce(ij.asset_scope, '')) = 'seek' THEN 1 ELSE 0 END) = t.seek_rank
          AND (CASE WHEN EXISTS (SELECT 1 FROM effective_video_shows evs WHERE evs.video_id=v.id AND evs.show_creator_id = ANY(sqlc.arg(priority_creator_ids)::uuid[]))
                    THEN 0 ELSE 1 END) = t.priority_rank
          AND (ij.created_at < t.created_at OR (ij.created_at = t.created_at AND ij.id < t.id))
        )
      );

-- EnqueueDownloadJob inserts a new download job.
-- name: EnqueueDownloadJob :one
INSERT INTO download_jobs (
    url,
    archived_by,
    status,
    refresh,
    extra_args
)
VALUES (
    sqlc.arg(url),
    sqlc.arg(archived_by),
    'queued',
    sqlc.arg(refresh),
    sqlc.arg(extra_args)
)
RETURNING *;

-- EnqueueDownloadJobOnce atomically reuses a queued, processing, or succeeded
-- top-level video job for the same canonical URL. Live channel URLs reuse
-- only active jobs, so the next broadcast starts a new capture. Explicit
-- redownload and format-selection actions use EnqueueDownloadJob instead.
-- A refresh fetches metadata only. Its in-flight key must never block media.
-- name: EnqueueDownloadJobOnce :one
WITH existing AS (
    SELECT dj.id
    FROM download_jobs dj
    WHERE dj.url = sqlc.arg(url)
      AND dj.kind = 'video'
      AND dj.parent_job_id IS NULL
      AND dj.status IN ('queued', 'processing', 'succeeded')
      AND dj.refresh = sqlc.arg(refresh)
      AND (dj.status <> 'succeeded' OR (NOT sqlc.arg(active_only)::boolean AND NOT dj.refresh))
    ORDER BY
      CASE dj.status WHEN 'processing' THEN 0 WHEN 'queued' THEN 1 ELSE 2 END,
      dj.created_at DESC
    LIMIT 1
),
inserted AS (
    INSERT INTO download_jobs (url, archived_by, status, refresh, extra_args, dedupe_key)
    SELECT sqlc.arg(url), sqlc.arg(archived_by), 'queued', sqlc.arg(refresh), sqlc.arg(extra_args),
           CASE WHEN sqlc.arg(refresh)::boolean THEN 'refresh:' || sqlc.arg(url)::text ELSE 'media:' || sqlc.arg(url)::text END
    WHERE NOT EXISTS (SELECT 1 FROM existing)
    ON CONFLICT (dedupe_key) WHERE dedupe_key IS NOT NULL AND status IN ('queued', 'processing')
    DO UPDATE SET dedupe_key = EXCLUDED.dedupe_key
    RETURNING id, (xmax <> 0) AS reused
)
SELECT id, reused FROM inserted
UNION ALL
SELECT id, TRUE AS reused FROM existing
LIMIT 1;

-- GetReusableDownloadJobForVideo returns an existing useful job for an
-- already-archived video instead of creating another download row.
-- name: GetReusableDownloadJobForVideo :one
SELECT *
FROM download_jobs
WHERE (video_id = sqlc.arg(video_id) OR (md5(url) = md5(sqlc.arg(video_src)::text) AND url = sqlc.arg(video_src)))
  AND kind = 'video' AND NOT refresh
  AND status IN ('queued', 'processing', 'succeeded')
ORDER BY
  CASE WHEN video_id = sqlc.arg(video_id) THEN 0 ELSE 1 END,
  CASE status WHEN 'processing' THEN 0 WHEN 'queued' THEN 1 ELSE 2 END,
  created_at DESC
LIMIT 1;

-- DequeueDownloadJob claims one queued download job. Playlist/channel-scan
-- jobs are claimed before video downloads: they are quick flat enumerations
-- whose expansion feeds the queue, and letting them ride FIFO behind a large
-- download backlog would delay watch scans (and playlist expansion) by hours.
-- name: DequeueDownloadJob :one
WITH exhausted AS (
    UPDATE download_jobs
    SET status='failed',
        last_error=CASE WHEN btrim(COALESCE(last_error,'')) = '' THEN 'attempt cap reached before claim' ELSE last_error || '; attempt cap reached before claim' END,
        finished_at=COALESCE(finished_at,NOW()), updated_at=NOW()
    WHERE id IN (
        SELECT id FROM download_jobs WHERE status='queued' AND attempts>=5
        ORDER BY created_at,id LIMIT 100 FOR UPDATE SKIP LOCKED
    )
    RETURNING id
), cte AS (
    SELECT id
    FROM download_jobs
    WHERE status = 'queued'
      AND attempts < 5
    ORDER BY (CASE
        WHEN kind IN ('playlist', 'metadata-catalog') THEN 0
        WHEN kind = 'metadata' THEN 2
        ELSE 1
      END), created_at
    LIMIT 1
    FOR UPDATE SKIP LOCKED
)
UPDATE download_jobs
SET status = 'processing',
    attempts = attempts + 1,
    started_at = COALESCE(started_at, NOW()),
    updated_at = NOW()
WHERE id IN (SELECT id FROM cte)
RETURNING *;

-- MarkDownloadJobSucceeded stores paths only while this worker still owns a running job.
-- name: MarkDownloadJobSucceeded :execrows
UPDATE download_jobs
SET status = 'succeeded',
    finished_at = NOW(),
    updated_at = NOW(),
    process_pid = NULL,
    spool_dir = sqlc.arg(spool_dir),
    info_json_path = sqlc.arg(info_json_path),
    last_error = NULL
WHERE id = sqlc.arg(id)
  AND status = 'processing';

-- MarkDownloadJobFailed stores error and marks job failed.
-- name: MarkDownloadJobFailed :execrows
UPDATE download_jobs
SET status = 'failed',
    finished_at = NOW(),
    updated_at = NOW(),
    process_pid = NULL,
    last_error = sqlc.arg(last_error)
WHERE id = sqlc.arg(id)
  AND status = 'processing';

-- EnqueueIngestJob inserts a new ingest job from a download job.
-- A second active full ingest for the same video is the existing row.
-- name: EnqueueIngestJob :one
WITH ins AS (
    INSERT INTO ingest_jobs (download_job_id, video_id, status)
    SELECT dj.id, dj.video_id, 'queued'
    FROM download_jobs dj
    WHERE dj.id = sqlc.arg(download_job_id)
    ON CONFLICT (video_id, scope_key)
        WHERE status IN ('queued', 'processing') AND video_id IS NOT NULL
        DO NOTHING
    RETURNING id, created_at, updated_at, download_job_id, status, attempts, last_error, started_at, finished_at, asset_scope
)
SELECT id, created_at, updated_at, download_job_id, status, attempts, last_error, started_at, finished_at, asset_scope
FROM ins
UNION ALL
SELECT ij.id, ij.created_at, ij.updated_at, ij.download_job_id, ij.status, ij.attempts, ij.last_error, ij.started_at, ij.finished_at, ij.asset_scope
FROM ingest_jobs ij
JOIN download_jobs dj ON dj.video_id = ij.video_id
WHERE dj.id = sqlc.arg(download_job_id)
  AND ij.video_id IS NOT NULL
  AND ij.status IN ('queued', 'processing')
  AND ij.scope_key = ''
  AND NOT EXISTS (SELECT 1 FROM ins)
LIMIT 1;

-- EnqueuePostIngestAssetsJob queues derived-asset generation on the same
-- download job after ingest has published playable media. asset_scope='all'
-- is what separates this claim from the parent ingest job.
-- A second active 'all' job for the video returns the existing row.
-- name: EnqueuePostIngestAssetsJob :one
WITH ins AS (
    INSERT INTO ingest_jobs (download_job_id, video_id, status, asset_scope)
    SELECT dj.id, dj.video_id, 'queued', 'all'
    FROM download_jobs dj
    WHERE dj.id = sqlc.arg(download_job_id)
      AND dj.video_id IS NOT NULL
    ON CONFLICT (video_id, scope_key)
        WHERE status IN ('queued', 'processing') AND video_id IS NOT NULL
        DO NOTHING
    RETURNING id, created_at, updated_at, download_job_id, status, attempts, last_error, started_at, finished_at, asset_scope
)
SELECT id, created_at, updated_at, download_job_id, status, attempts, last_error, started_at, finished_at, asset_scope
FROM ins
UNION ALL
SELECT ij.id, ij.created_at, ij.updated_at, ij.download_job_id, ij.status, ij.attempts, ij.last_error, ij.started_at, ij.finished_at, ij.asset_scope
FROM ingest_jobs ij
JOIN download_jobs dj ON dj.video_id = ij.video_id
WHERE dj.id = sqlc.arg(download_job_id)
  AND ij.status IN ('queued', 'processing')
  AND ij.scope_key = 'all'
  AND NOT EXISTS (SELECT 1 FROM ins)
LIMIT 1;

-- RecoverStuckIngestJobs requeues a processing job whose heartbeat is stale.
-- updated_at is the heartbeat. The ingest service runs this on startup and
-- every couple of minutes. It does not increment attempts.
-- name: RecoverStuckIngestJobs :execrows
UPDATE ingest_jobs
SET status = 'queued',
    updated_at = NOW()
WHERE status = 'processing'
  AND updated_at < NOW() - INTERVAL '5 minutes';

-- FailExcessiveRetryIngestJobs permanently fails jobs that have been retried too many times.
-- This prevents zombie jobs from wasting workers indefinitely.
-- The ingest service records video.download_failed for returned video ingests.
-- name: FailExcessiveRetryIngestJobs :many
UPDATE ingest_jobs AS ij
SET status = 'failed',
    last_error = CASE
      WHEN btrim(COALESCE(ij.last_error,'')) = '' THEN 'exceeded maximum retry attempts'
      ELSE ij.last_error || '; exceeded maximum retry attempts'
    END,
    finished_at = NOW(),
    updated_at = NOW()
FROM download_jobs AS dj
WHERE dj.id = ij.download_job_id
  AND ij.status = 'queued'
  AND ij.attempts >= 5
RETURNING ij.asset_scope, dj.video_id, dj.id AS download_job_id, dj.url, dj.kind;

-- DequeueIngestJob claims one queued ingest or derived-asset job.
-- asset_jobs=false claims media ingest: spool/info.json and no asset_scope.
-- asset_jobs=true claims generation: no spool, or asset_scope set (including
-- post-ingest 'all' jobs that share the original download row).
-- Returns video_id for asset regeneration jobs (NULL until ingest links it).
-- Skips jobs that have already been retried too many times.
-- name: DequeueIngestJob :one
WITH cte AS (
    SELECT ij.id
    FROM ingest_jobs ij
    JOIN download_jobs dj ON dj.id = ij.download_job_id
    LEFT JOIN videos v ON v.id = dj.video_id
    LEFT JOIN channels ch ON ch.id = v.channel_row_id
    WHERE ij.status = 'queued'
      AND ij.attempts < 5
      -- Derived assets must describe the final master, not a growing prefix.
      AND (NOT sqlc.arg(asset_jobs)::boolean OR NOT COALESCE(v.ingest_open,false))
      AND (
        CASE WHEN sqlc.arg(asset_jobs)::boolean THEN
          (
            (
              (dj.info_json_path IS NULL OR btrim(dj.info_json_path) = '')
              AND (dj.spool_dir IS NULL OR btrim(dj.spool_dir) = '')
            )
            OR (ij.asset_scope IS NOT NULL AND btrim(ij.asset_scope) <> '')
          )
        ELSE
          (
            (
              (dj.info_json_path IS NOT NULL AND btrim(dj.info_json_path) <> '')
              OR (dj.spool_dir IS NOT NULL AND btrim(dj.spool_dir) <> '')
            )
            AND (ij.asset_scope IS NULL OR btrim(ij.asset_scope) = '')
          )
        END
      )
    -- Seek sheets decode the whole master. Claim every other asset job first.
    -- Priority-show episodes jump the asset queue. Ingest (asset_jobs=false)
    -- keeps arrival order.
    ORDER BY
      CASE WHEN btrim(coalesce(ij.asset_scope, '')) = 'seek' THEN 1 ELSE 0 END,
      CASE
        WHEN sqlc.arg(asset_jobs)::boolean
         AND EXISTS (SELECT 1 FROM effective_video_shows evs WHERE evs.video_id=v.id AND evs.show_creator_id = ANY(sqlc.arg(priority_creator_ids)::uuid[]))
        THEN 0 ELSE 1
      END,
      ij.created_at
    LIMIT 1
    FOR UPDATE OF ij SKIP LOCKED
)
UPDATE ingest_jobs AS ij
SET status = 'processing',
    attempts = ij.attempts + 1,
    started_at = NOW(),
    updated_at = NOW()
FROM download_jobs AS dj
WHERE ij.id IN (SELECT id FROM cte)
  AND dj.id = ij.download_job_id
RETURNING
    ij.id AS ingest_job_id,
    ij.started_at AS claim_started_at,
    ij.download_job_id,
    dj.url AS url,
    dj.archived_by AS archived_by,
    dj.refresh AS refresh,
    dj.spool_dir AS spool_dir,
    dj.info_json_path AS info_json_path,
    dj.video_id AS video_id,
    ij.asset_scope AS asset_scope,
    dj.extra_args AS extra_args,
    dj.kind AS kind;

-- HeartbeatIngestJob touches updated_at and stores progress so a long ffmpeg
-- run is not treated as a dead worker. progress is {"step","percent"}.
-- name: HeartbeatIngestJob :exec
UPDATE ingest_jobs
SET updated_at = NOW(),
    progress = sqlc.arg(progress)::jsonb
WHERE id = sqlc.arg(id)
  AND status = 'processing';

-- SetIngestJobVideo stamps the video on an ingest row so the one-active index applies.
-- name: SetIngestJobVideo :exec
UPDATE ingest_jobs
SET video_id = sqlc.arg(video_id)
WHERE id = sqlc.arg(id)
  AND (video_id IS NULL OR video_id <> sqlc.arg(video_id));

-- MarkIngestJobSucceeded marks ingest done.
-- name: MarkIngestJobSucceeded :exec
UPDATE ingest_jobs
SET status = 'succeeded',
    finished_at = NOW(),
    updated_at = NOW(),
    last_error = NULL
WHERE id = sqlc.arg(id);

-- MarkIngestJobFailed marks ingest failed.
-- name: MarkIngestJobFailed :exec
UPDATE ingest_jobs
SET status = 'failed',
    finished_at = NOW(),
    updated_at = NOW(),
    last_error = sqlc.arg(last_error)
WHERE id = sqlc.arg(id);

-- LinkDownloadJobVideo stores the created video id.
-- name: LinkDownloadJobVideo :exec
UPDATE download_jobs
SET video_id = sqlc.arg(video_id),
    updated_at = NOW()
WHERE id = sqlc.arg(id);

-- name: LockOwnedDownloadJobForRetry :one
SELECT * FROM download_jobs
WHERE id = sqlc.arg(id) AND archived_by = sqlc.arg(archived_by)
FOR UPDATE;

-- A web retry must still own the terminal state the handler authorized.
-- Asset jobs have no source download to restart.
-- name: RetryDownloadJobIfStatus :execrows
UPDATE download_jobs
SET status = 'queued', last_error = NULL, started_at = NULL, finished_at = NULL,
    attempts = 0, process_pid = NULL, finish_partial = FALSE, updated_at = NOW()
WHERE id = sqlc.arg(id) AND status = sqlc.arg(status)
  AND status IN ('failed','succeeded')
  AND kind <> 'assets'
  AND NOT (refresh AND attempts = 0 AND started_at IS NULL AND finished_at IS NULL
           AND video_id IS NOT NULL AND COALESCE(btrim(spool_dir),'') = ''
           AND COALESCE(btrim(info_json_path),'') = '');

-- RetryDownloadJob resets a job to queued status for retry.
-- name: RetryDownloadJob :exec
UPDATE download_jobs
SET status = 'queued',
    last_error = NULL,
    started_at = NULL,
    finished_at = NULL,
    attempts = 0,
    process_pid = NULL,
    finish_partial = FALSE,
    updated_at = NOW()
WHERE id = sqlc.arg(id)
  AND status = 'failed';

-- RecoverStuckDownloadJobs resets every processing download on service startup
-- except captures the user asked to keep. This process is the only downloader.
-- A restart leaves those rows processing with a fresh updated_at, because the
-- worker heartbeats that column, so an age cutoff never matches and the job
-- stays orphaned. Requeueing a kept live capture would record the rest of it.
-- Refund the interrupted claim: a service restart is not a download failure.
-- name: RecoverStuckDownloadJobs :exec
UPDATE download_jobs
SET status = 'queued',
    attempts = GREATEST(attempts - 1, 0),
    process_pid = NULL,
    updated_at = NOW()
WHERE status = 'processing'
  AND finish_partial = FALSE;

-- ReleasePartialFinishDownloads clears the pid on a kept capture after a
-- restart so the downloader can archive the spool without launching yt-dlp.
-- name: ReleasePartialFinishDownloads :exec
UPDATE download_jobs
SET process_pid = NULL,
    updated_at = NOW()
WHERE status = 'processing'
  AND finish_partial = TRUE;

-- RequestDownloadFinish marks a running video download to stop and keep.
-- A null pid is held as -2 so the orphan archive loop does not rename the
-- spool while this process is still writing it. -1 means that loop owns it.
-- name: RequestDownloadFinish :execrows
UPDATE download_jobs
SET finish_partial = TRUE,
    process_pid = COALESCE(process_pid, -2),
    updated_at = NOW()
WHERE id = sqlc.arg(id)
  AND status = 'processing'
  AND kind = 'video'
  AND refresh = FALSE
  AND finish_partial = FALSE;

-- ReopenFailedDownloadForFinish archives a failed download's spool instead of
-- starting the capture over. Used when the process died before the kept file
-- was ingested.
-- name: ReopenFailedDownloadForFinish :execrows
UPDATE download_jobs
SET status = 'processing',
    finish_partial = TRUE,
    process_pid = NULL,
    last_error = NULL,
    finished_at = NULL,
    updated_at = NOW()
WHERE id = sqlc.arg(id)
  AND status = 'failed'
  AND kind = 'video'
  AND refresh = FALSE
  AND video_id IS NULL;

-- ClaimPartialFinish locks one kept capture whose downloader is gone.
-- process_pid -1 means this process is archiving it.
-- name: ClaimPartialFinish :one
UPDATE download_jobs
SET process_pid = -1,
    updated_at = NOW()
WHERE id = (
    SELECT id
    FROM download_jobs
    WHERE status = 'processing'
      AND finish_partial = TRUE
      AND process_pid IS NULL
    ORDER BY updated_at
    LIMIT 1
    FOR UPDATE SKIP LOCKED
)
RETURNING *;

-- UpdateDownloadJobPID stores the process ID of the running download.
-- name: UpdateDownloadJobPID :exec
UPDATE download_jobs
SET process_pid = sqlc.arg(process_pid),
    updated_at = NOW()
WHERE id = sqlc.arg(id)
  AND status = 'processing';

-- GetDownloadJobPID retrieves the process ID for a job.
-- name: GetDownloadJobPID :one
SELECT process_pid
FROM download_jobs
WHERE id = sqlc.arg(id);

-- ArchiveJob marks a job as archived (soft delete).
-- name: ArchiveJob :exec
UPDATE download_jobs
SET archived = TRUE,
    updated_at = NOW()
WHERE id = sqlc.arg(id);

-- UnarchiveJob unmarks a job from archived status.
-- name: UnarchiveJob :exec
UPDATE download_jobs
SET archived = FALSE,
    updated_at = NOW()
WHERE id = sqlc.arg(id);

-- ArchiveJobs marks multiple jobs as archived (batch operation).
-- name: ArchiveJobs :exec
UPDATE download_jobs
SET archived = TRUE,
    updated_at = NOW()
WHERE id = ANY(sqlc.arg(job_ids)::uuid[]);

-- EnqueueUploadIngestJob creates a download + ingest job pair for a local file upload.
-- The download_job is pre-marked as succeeded (no yt-dlp download needed).
-- name: EnqueueUploadIngestJob :one
WITH new_download_job AS (
    INSERT INTO download_jobs (
        url,
        archived_by,
        status,
        refresh,
        spool_dir,
        info_json_path,
        finished_at
    )
    VALUES (
        sqlc.arg(url),
        sqlc.arg(archived_by),
        'succeeded',
        false,
        sqlc.arg(spool_dir),
        sqlc.arg(info_json_path),
        NOW()
    )
    RETURNING *
),
new_ingest_job AS (
    INSERT INTO ingest_jobs (
        download_job_id,
        status
    )
    SELECT new_download_job.id, 'queued'
    FROM new_download_job
    RETURNING *
)
SELECT
    new_ingest_job.id AS ingest_job_id,
    new_download_job.id AS download_job_id
FROM new_ingest_job, new_download_job;

-- EnqueueAssetRegenerationJob creates a download + ingest job pair for regenerating assets.
-- asset_scope: NULL = all assets, or one of 'thumbnail', 'preview', 'seek', 'waveform'.
-- The video row is locked so two clicks insert one active job. ON CONFLICT
-- returns the existing active row for that video and scope.
-- name: EnqueueAssetRegenerationJob :one
WITH locked AS (
    SELECT v.id, v.src, v.archived_by
    FROM videos v
    WHERE v.id = sqlc.arg(video_id)
    FOR UPDATE
),
existing AS (
    SELECT ij.id AS ingest_job_id, ij.download_job_id, ij.video_id
    FROM ingest_jobs ij
    WHERE ij.video_id = (SELECT id FROM locked)
      AND ij.scope_key = coalesce(NULLIF(sqlc.narg(asset_scope)::text,''), 'all')
      AND ij.status IN ('queued', 'processing')
    LIMIT 1
),
new_download AS (
    INSERT INTO download_jobs (url, archived_by, refresh, status, video_id, kind)
    SELECT v.src, v.archived_by, true, 'succeeded', v.id, 'assets'
    FROM locked v
    WHERE NOT EXISTS (SELECT 1 FROM existing)
    RETURNING id, video_id
),
new_ingest AS (
    INSERT INTO ingest_jobs (download_job_id, video_id, status, asset_scope)
    SELECT nd.id, nd.video_id, 'queued', coalesce(NULLIF(sqlc.narg(asset_scope)::text,''),'all')
    FROM new_download nd
    ON CONFLICT (video_id, scope_key)
        WHERE status IN ('queued', 'processing') AND video_id IS NOT NULL
        DO NOTHING
    RETURNING id AS ingest_job_id, download_job_id, video_id
)
SELECT ingest_job_id, download_job_id, video_id FROM new_ingest
UNION ALL
SELECT ingest_job_id, download_job_id, video_id FROM existing
WHERE NOT EXISTS (SELECT 1 FROM new_ingest)
LIMIT 1;

-- EnqueuePlaylistJob inserts a parent "playlist" job. The downloader expands it
-- into child video jobs (see EnqueueChildDownloadJobs) rather than downloading.
-- name: EnqueuePlaylistJob :one
INSERT INTO download_jobs (
    url,
    archived_by,
    status,
    kind
)
VALUES (
    sqlc.arg(url),
    sqlc.arg(archived_by),
    'queued',
    'playlist'
)
RETURNING *;

-- EnqueueChildDownloadJobs bulk-inserts one normal video download job per URL,
-- all linked to a parent playlist job. Each insert fires the download_jobs
-- NOTIFY trigger, so existing downloader workers pick them up unchanged.
-- name: EnqueueChildDownloadJobs :execrows
INSERT INTO download_jobs (url, archived_by, status, kind, parent_job_id)
SELECT u, sqlc.arg(archived_by), 'queued', 'video', sqlc.arg(parent_job_id)
FROM unnest(sqlc.arg(urls)::text[]) AS u;

-- EnqueueMetadataCatalogJob inserts a parent job that fans out metadata-only children.
-- name: EnqueueMetadataCatalogJob :one
INSERT INTO download_jobs (
    url,
    archived_by,
    status,
    kind
)
VALUES (
    sqlc.arg(url),
    sqlc.arg(archived_by),
    'queued',
    'metadata-catalog'
)
RETURNING *;

-- EnqueueChildMetadataJobs bulk-inserts skip-download metadata jobs for catalog expansion.
-- name: EnqueueChildMetadataJobs :execrows
INSERT INTO download_jobs (url, archived_by, status, kind, parent_job_id)
SELECT u, sqlc.arg(archived_by), 'queued', 'metadata', sqlc.arg(parent_job_id)
FROM unnest(sqlc.arg(urls)::text[]) AS u;

-- CompletePlaylistJob marks a playlist parent job done after fan-out and records
-- how many child jobs were enqueued (batch_total) and a human label (batch_label).
-- name: CompletePlaylistJob :exec
UPDATE download_jobs
SET status = 'succeeded',
    finished_at = NOW(),
    updated_at = NOW(),
    batch_total = sqlc.arg(batch_total),
    batch_label = sqlc.arg(batch_label),
    last_error = NULL
WHERE id = sqlc.arg(id);
