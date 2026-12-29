# Link to yt-dlp: enqueue through ingest job

Read-only audit of the Rewind source. Citations are source lines as of this read. Where a comment or MCP schema disagrees with the code that runs, the code is what this report describes.

There is **no `priority` column** on `download_jobs`. The `DownloadJob` struct (`internal/db/models_gen.go` lines 979–1006) has `url`, `status`, `dedupe_key`, `kind`, `extra_args`, `refresh`, `parent_job_id`, `watch_id`, `finish_partial`, and the usual attempt/error/spool fields. Queue order is a `CASE` on `kind`, then `created_at` (`internal/db/sql/queries/job_queries.sql` lines 171–176).

SponsorBlock is **not** a yt-dlp flag. Skip segments are fetched later by `internal/sponsorblock` when markers are rendered (`cmd/web/handlers/api/video_api/markers.go`).

The header comment on `(*ytdlp.Client).Download` says the call fetches chapters and descriptions (`pkg/ytdlp/download.go` lines 17–18). The argv does not pass `--write-description`, `--embed-chapters`, or `--write-chapters`. Chapters and description ride inside `.info.json` only if yt-dlp puts them there.

---

## 1. Flow

```mermaid
flowchart TD
  subgraph doors [Doors that insert download_jobs]
    WEB["POST /archive, GET /bookmarklet, POST /api/download-jobs"]
    EXT["POST /api/extension/archive"]
    MCP["MCP enqueue_download, refresh_video_metadata, index_url, index_channel_descriptions"]
    SN["Show-note materialize action=archive and RunMaterializations"]
    FORCE["POST redownload and download-format: EnqueueDownloadJob, no dedupe"]
    DISC["POST comments/fetch: kind comments or live-chat"]
    WATCH["watched_channels row then watchSchedulerLoop inserts kind=playlist"]
    CRAWL["catalog_crawls then catalogCrawlLoop inserts kind=metadata"]
    SUB["subtitleBackfillLoop inserts kind=metadata"]
    IDX["metadata-catalog parent fans out kind=metadata children"]
    PL["playlist parent fans out kind=video children"]
  end

  doors --> DJ["download_jobs status=queued"]
  DJ --> NTF["AFTER INSERT trigger pg_notify download_jobs"]
  NTF --> WK["downloadWorker DequeueDownloadJob"]
  POLL["idle poll 30s"] --> WK
  WK --> KIND{kind}
  KIND -->|playlist with watch_id| SCAN["flat channel listing then child video or metadata jobs"]
  KIND -->|playlist| EXP["flat playlist then child video jobs"]
  KIND -->|metadata-catalog| CAT["flat listing then child metadata jobs"]
  KIND -->|comments or live-chat| CMT["GetInfo comments or live_chat into DB, no ingest_jobs"]
  KIND -->|metadata or refresh| META["skip-download info, thumb, subs"]
  KIND -->|video| YT["probe then yt-dlp Download"]
  YT --> SPOOL["SPOOL_DIR/downloads/job-uuid/"]
  META --> SPOOL
  SPOOL --> OK["MarkDownloadJobSucceeded"]
  OK --> IJ["ingest.EnqueueForDownload inserts ingest_jobs"]
  YT -->|live| GROW["watchGrowingDownload publishes HLS or a playable MP4 and may insert videos row"]
  GROW --> IJ
```

Uploads and asset regeneration insert a `download_jobs` row already `succeeded` and an `ingest_jobs` row in the same statement. The download role never runs yt-dlp for them. They are listed in the entry table and then left out of the argv section.

---

## 2. Entry points

`archival.EnqueueURL` / `EnqueueURLOpts` (`internal/archival/enqueue.go` lines 65–174) is the shared user-URL door. It does not insert a playlist row and a video row for the same URL. Order:

1. Reject a non-OSS `TenantID` (`enqueue.go` lines 75–78). OSS tenant is the only path this helper accepts.
2. Empty URL errors.
3. `videoid.IsLiveChannelURL` first (`enqueue.go` lines 92–98, classifier `internal/videoid/classify.go` lines 91–178). YouTube `/{@handle|channel|c}/…/live`, Kick `/{user}`, Twitch `/{user}`. Those become a **video** job with `activeOnly=true`, not a playlist expansion. `NormalizeSourceURL` rewrites the stored URL when it succeeds.
4. Else `videoid.IsPlaylistOrChannelURL` (`classify.go`). YouTube-centric: `/playlist`, `list=` without `v=`, `/results`, `/search`, `/channel/`, `/c/`, `/user/`, `/@`. A `/watch?v=` URL is a single video even with `list=`. Non-YouTube is a collection when the path contains `/playlist`, and for a Fourthwall membership catalog whose path is exactly `/supporters/videos` (benavery.live and other shops). `/supporters/videos/{id}`, `/supporters/video_embeds/{id}`, and `/supporters/live_streams/{id}` stay single videos. A Rumble channel URL submitted here is a single video job, not a fan-out. Insert is `EnqueuePlaylistJob` (`job_queries.sql` lines 604–619): `url`, `archived_by`, `status='queued'`, `kind='playlist'`. No `dedupe_key`, no `extra_args`. `EnqueueURLOpts.ExtraArgs` are ignored for this branch (`enqueue.go` lines 69–70).
5. Else normalize the URL (`videoid.NormalizeSourceURL`, `internal/videoid/videoid.go` lines 135–199): https, canonical host (`twitter.com` to `x.com`, `youtu.be` to `youtube.com/watch?v={id}` keeping only `v`), strip fragment and userinfo.
6. Kick VOD: `download.TryReuseKickVOD` (`internal/download/kick_identity.go` lines 248–308). A matching finished capture returns that capture's reusable download job and does not insert. Probe failure falls through. It does not start a download.
7. If `videos.src` already exists and `media != 'metadata'`, save the user library row and reuse `GetReusableDownloadJobForVideo` (`job_queries.sql` lines 138–149: same `video_id` or same `url`, status in `queued|processing|succeeded`). If none, insert with `refresh=true`. A `media='metadata'` catalog placeholder is a full download (`refresh=false`) so ingest can upgrade the same row (`enqueue.go` lines 127–136).
8. Insert via `EnqueueDownloadJobOnce` (`job_queries.sql` lines 107–136).

`EnqueueDownloadJobOnce` writes `url`, `archived_by`, `status='queued'`, `refresh`, `extra_args`, `dedupe_key=url`. Reuse rules:

- Existing top-level `kind='video'` row, `parent_job_id IS NULL`, same `url`, status in `queued|processing|succeeded`, newest processing then queued then succeeded.
- `active_only` (live channel URLs) drops `succeeded` rows and drops `refresh` rows, so the next broadcast can insert a new capture while a queued or processing non-refresh job is still reused.
- Unique partial index `download_jobs_active_dedupe_idx` on `dedupe_key` where `dedupe_key IS NOT NULL AND status IN ('queued','processing')` (`internal/db/sql/migrations/00055_download_job_dedupe.sql` lines 4–7). Conflict updates `dedupe_key` to itself and returns the existing id (`reused=true`).
- A succeeded row is not in that unique index, so a later insert of the same URL is allowed once the CTE no longer considers it reusable (live `active_only`, or a caller that uses `EnqueueDownloadJob` instead).

On success, `RecordUserDownloadRequest` inserts `user_download_requests` (`internal/db/sql/queries/user_library_queries.sql` lines 13–17). That is not a `download_jobs` column. `SaveUserVideo` runs only when a video row already exists.

Video id at enqueue time is **not** written on a normal video job. Deterministic ids are `videoid.VideoUUID(domain, extractorID)` = UUIDv5 (`internal/videoid/videoid.go` lines 57–75). Playlist and watch expansion use that to skip videos already in `videos` (`internal/download/playlist.go` lines 27–31, 97–120). Ingest later links `download_jobs.video_id`. Live capture can link it earlier (`internal/ingest/live_capture_video.go` lines 89–141).

| Door | Route or tool | Function | File:line | What it writes |
| --- | --- | --- | --- | --- |
| Home URL form | `POST /archive` | `content.HandleArchiveSubmit` | `cmd/web/internal/web/server.go:942`, `cmd/web/handlers/content/archive.go:20` | `EnqueueURL`. 404 when the Live product flag is set (`archive.go:22–24`). |
| Bookmarklet | `GET /bookmarklet?url=` | `content.HandleBookmarklet` | `server.go:940`, `cmd/web/handlers/content/bookmarklet.go:15` | `EnqueueURL`. |
| JSON create | `POST /api/download-jobs` | `job_api.HandleCreateDownload` | `server.go:631`, `cmd/web/handlers/api/job_api/create.go:15` | `EnqueueURLOpts` with `LiveExtraArgs(live_from_start, wait_for_video, media_url)`. |
| Extension | `POST /api/extension/archive` | `Webserver.HandleAPIExtensionArchive` | `server.go:708`, `cmd/web/internal/web/extension.go:454` | Same `LiveExtraArgs` from JSON `url`, `live_from_start`, `wait_for_video`, `media_url` (`extension.go:27–32`). Bearer token user. 404 on Live product. |
| MCP archive | tool `enqueue_download` | `enqueueDownload` | `internal/mcp/server.go:230`, `internal/mcp/tools_more.go:1021` | `EnqueueURLOpts` + `LiveExtraArgs(live_from_start, wait_for_video, "")`. No `media_url`. Requires mcp write. |
| MCP metadata refresh of an archived video | tool `refresh_video_metadata` | `refreshVideoMetadata` | `internal/mcp/server.go:271`, `tools_more.go:1475` | `EnqueueURL` on `videos.src`. That is a download job, usually `refresh=true` if media is already a file. Not the background metadata loop. |
| MCP captions index | tool `index_url` | `indexURL` | `server.go:200`, `tools_more.go:1040` | `EnqueueMetadataCatalogJob`: `kind='metadata-catalog'`, `status='queued'` (`job_queries.sql:629–643`). No media. |
| MCP channel descriptions | tool `index_channel_descriptions` | `indexChannelDescriptions` | `server.go:194`, `tools_more.go:463` | Same metadata-catalog insert, URL from channel overview or `canonical_url`. |
| MCP catalog crawl | `index_channel_catalog`, `index_creator_catalog` | `indexChannelCatalogMCP`, `indexCreatorCatalogMCP` | `server.go:197–198`, `internal/mcp/creator_search.go:623` and `:648` | `catalog.IndexChannel` / `IndexCreator` insert `catalog_crawls`, not `download_jobs` (`internal/catalog/catalog.go:151–168`). The download role's crawl loop later inserts metadata jobs. |
| Channel catalog form | `POST /channels/view/catalog` | `content.HandleIndexChannelCatalog` | `server.go:926`, `cmd/web/handlers/content/channels.go:33` | `catalog.IndexChannel`. |
| Channel metadata form | `POST /channels/view/index-metadata` | `content.HandleIndexChannelMetadata` | `server.go:925`, `channels.go:175` | `EnqueueMetadataCatalogJob` on `channels.canonical_url`. |
| Creator catalog form | `POST /creators/:id/catalog` | `content.HandleCreatorCatalog` | `server.go:905`, `cmd/web/handlers/content/creators.go:94` | `catalog.IndexCreator`. |
| Catalog crawl control | `POST /catalog-crawls/:id/:action` | `content.HandleCatalogCrawlControl` | `server.go:929`, `channels.go:73` | Updates `catalog_crawls.status` only (`pause|resume|cancel|retry`). |
| Follow | `POST /api/watches` | `watch_api.HandleCreate` | `server.go:660`, `cmd/web/handlers/api/watch_api/watches.go:56` | `watched_channels` with `next_scan_at=now()`. Does not insert `download_jobs`. 404 on Live product. |
| Follow now | `POST /api/watches/:id/scan` | `watch_api.HandleScanNow` | `server.go:662`, `watches.go:203` | `next_scan_at=now()`. |
| MCP follow | tool `follow_channel` | `followChannel` | `server.go:234`, `tools_more.go:1184` | `CreateWatchedChannel`, cron `@daily`, `backfill=false`, `next_scan_at=now()`. |
| Watch scheduler | download role loop | `watchSchedulerLoop` → `scheduleDueWatches` | `internal/download/watch.go:46` and `:64` | `EnqueueWatchScanJob`: `kind='playlist'`, `watch_id` set (`internal/db/sql/queries/watched_channel_queries.sql:123–129`). Claim skips a watch that already has a queued or processing playlist job (`watched_channel_queries.sql:97–113`). Interval 15s, batch 10. |
| Playlist expansion | inside a claimed playlist job with no `watch_id` | `processPlaylistJob` | `internal/download/playlist.go:32` | `EnqueueChildDownloadJobs`: one `kind='video'` row per new URL, `parent_job_id` set, **no `dedupe_key`** (`job_queries.sql:621–627`). Cap `--playlist-end 5000`. Parent `CompletePlaylistJob` sets parent `succeeded` and does not insert `ingest_jobs`. |
| Watch expansion | claimed playlist job with `watch_id` | `processWatchScanJob` → `runWatchScan` | `watch.go:111` and `:155` | Flat listing. First scan depth 5000, later scans 100, escalate if the head window is entirely unseen. Seen-ledger drops repeats. First scan with `backfill=false` records seen and enqueues nothing (`watch.go:210`). Backfill limits can drop older entries (`backfill_limits.go`). `capture!='catalog'` inserts child **video** jobs; `capture='catalog'` inserts `EnqueueCatalogMetadataJobs` (`watch.go:253–270`). Parent marked succeeded. `observeChannelLive` publishes webhook events only; it does not enqueue a download (`internal/download/live_event.go:33–84`). |
| Catalog crawl loop | download role | `catalogCrawlLoop` | `internal/download/catalog.go:22` | Claims `catalog_crawls`. Flat page via `ListPlaylistEntries` plus `RateLimitArgs` and playlist start/end. Rows that already have public stats become `videos` upserts (`media` stays metadata) and are **not** download jobs (`catalog.go:113–122`). Other new or caption-missing URLs: `EnqueueCatalogMetadataJobs` (`catalog_crawl_queries.sql:102–105`), `kind='metadata'`, no dedupe key. Rumble listings that already stored counts are also excluded from subtitle backfill. |
| Subtitle backfill | download role | `subtitleBackfillLoop` | `catalog.go:154` | Every 10 minutes, `EnqueueSubtitleBackfillJobs` limit 50 (`catalog_crawl_queries.sql:107–125`). `kind='metadata'`, `url=videos.src`, `archived_by=videos.archived_by`. Skips videos that have a transcript, `subtitle_state='unavailable'`, non-http src, Rumble metadata rows that already have `upload_date`, or any queued/processing download job for that `video_id` or `src`. |
| Metadata-catalog fan-out | claimed `kind='metadata-catalog'` | `processMetadataCatalogJob` | `internal/download/metadata.go:39` | Flat list, `--playlist-end 400`, rate-limit args. Up to 80 URLs that are missing or lack a transcript and are not `subtitle_state=unavailable`. `EnqueueChildMetadataJobs` (`job_queries.sql:645–649`): `kind='metadata'`, `parent_job_id` set. Parent `succeeded`, no ingest row. |
| Redownload | `POST /api/videos/:id/redownload` | `video_api.HandleRedownload` | `server.go:596`, `cmd/web/handlers/api/video_api/redownload.go:17` | `EnqueueDownloadJob` (`job_queries.sql:89–105`): always a new row, `refresh=false`, `extra_args='{}'`. Bypasses dedupe. Needs `ActionVideoWrite`. |
| Format pick | `POST /api/videos/:id/download-format` | `video_api.HandleDownloadFormat` | `server.go:597`, `download_format.go:15` | `EnqueueDownloadJob` with `extra_args=["-f", "{ids}/best"]`. |
| Manual comments or live chat | `POST /api/videos/:id/comments/fetch?kind=` | `video_api.HandleFetchVideoComments` | `server.go:555`, `comments_fetch.go:17` | `EnqueueManualCommentFetch` (`internal/db/sql/queries/manual_comment_queries.sql:1–9`). `kind` is `comments` or `live-chat` (`internal/download/manual_comments.go:15–16`; query `live_chat` is rewritten). `video_id` set. `dedupe_key='manual-discussion:'\|\|kind\|\|':'\|\|video_id`. Same partial unique index. |
| Show note, one reference | `POST /api/show-notes/:id/references/:referenceId/materialize` body `action=archive` | `shownote_api.HandleMaterializeReference` | `server.go:677`, `materialize.go:28` and `:81` | `EnqueueURL` on `ref.SourceUri`, then `show_note_references.download_job_id`. Blocked when `plugin.LiveIngest()` is installed (`materialize.go:344–347`). |
| Show note, accepted agent refs | web role, not a route | `RunMaterializations` → `confirmAcceptedAgentReferences` | `server.go:136`, `materialize.go:361` and `:324` | Same `EnqueueURL` for external refs that are not already a video. Started with the web server, not the download role. |
| Retry | `POST /api/jobs/:id/retry` | `job_api.HandleRetry` | `server.go:632`, `retry.go:27` | `RetryDownloadJob`: `failed` → `queued`, `attempts=0` (`job_queries.sql:406–417`). Succeeded needs `force=true`. Does not insert a row. `kind=assets` is rejected. |
| Stop and keep | `POST /api/jobs/:id/finish` | `job_api.HandleFinish` | `server.go:634`, `finish.go:12` | Processing video, not refresh: `finish_partial=true` (`job_queries.sql:441–453`). Failed, no `video_id`: status back to `processing`, `finish_partial=true`, pid cleared (`job_queries.sql:455–470`). |
| Cancel | `POST /api/jobs/:id/cancel` | `job_api.HandleCancel` → `download.CancelJob` | `server.go:633`, `cancel.go:16`, `internal/download/cancel.go:27` | `RequestDownloadCancellation` (`download_cancel_queries.sql:1–14`): `queued` or `processing`, and not `finish_partial`, to `cancelled`. |
| Multipart upload | `POST /api/upload` | `upload_api.HandleUpload` | `server.go:629`, `upload.go:32` and `:102` | Writes `/downloads/.upload-spool/{id}/` (`upload.go:28–29`) and `EnqueueUploadIngestJob`: download row **already `succeeded`**, plus `ingest_jobs` (`job_queries.sql:525–561`). Download role does not claim it. |
| Tus complete | `POST /api/uploads/:videoId/complete` | `handleTusComplete` | `upload_api/tus.go:79–87` and `:277` | Same pre-succeeded download + ingest insert. Mount skipped when Live ingest plugin is installed (`tus.go:82–84`). |
| Asset regen | `POST /api/videos/:id/regenerate-assets` | `video_api.HandleRegenerateAssets` | `server.go:598`, `regenerate_assets.go:26` | `EnqueueAssetRegenerationJob`: download `kind='assets'`, `status='succeeded'`, `refresh=true`, plus ingest with `asset_scope` (`job_queries.sql:563–602`). Not claimed as a yt-dlp job (`Dequeue` still could claim a queued assets row, but this insert is already succeeded). |
| Admin bulk assets | `POST /admin/refresh-assets` | `admin.HandleAdminRefreshAssets` | `server.go:446` and `:485`, `cmd/web/handlers/admin/refresh_assets.go:15` | Same asset insert per video. |
| Ingest catch-up | ingest role, not a door from a URL | `internal/ingest/jobs.go:282`, `internal/ingest/catchup.go:1156` and `:1225` | those lines | Same asset insert. Included so a `kind='assets'` row is not mistaken for a yt-dlp job. |

`LiveExtraArgs` (`enqueue.go:26–44`) may append `--live-from-start`, `--wait-for-video {seconds}` capped at `86400`, and `--rewind-media-url {http(s) url}`. It does not add `--no-live-from-start`, `--downloader`, or `-f`. The MCP schema text says `wait_for_video` is a retry interval (`tools_more.go:49`). The code passes that integer straight through as yt-dlp's `--wait-for-video` seconds.

Background comment catchup does **not** run. `ClaimVideosForCommentCatchup` (`internal/db/sql/queries/video_queries.sql:133–151`) has no caller except the generated method. `fetchAndIngestComments` (`internal/download/comment_catchup.go:17–18`) says no background loop calls it, and a repo search found no caller. Comments during download are the manual `comments` / `live-chat` jobs only.

---

## 3. Download role

Two process entries call the same `download.Start`:

- `cmd/web/main.go` → `pkg/rewindapp.Run`. Role `download` starts when `REWIND_ROLES` contains `download` or `downloader`. Default roles are `web,download,ingest,encode,alignment,sfu,migrate` (`pkg/rewindapp/run.go:36` and `:192–194`).
- `cmd/downloader/main.go:16–45` always calls `download.Start`.

`Start` (`internal/download/download.go:39–121`):

- Spool root: `SPOOL_DIR`, else `/spool` (`download.go:32–47`). Creates `{spool}/downloads` mode `0755`. Job directories are `{spool}/downloads/{job-uuid}/`, not `/spool/{job-id}/` (`download.go:297`).
- Binary: `YTDLP_PATH`, else `/usr/local/bin/yt-dlp` (`download.go:53–56`).
- Unless `YTDLP_PINNED` is non-empty, startup runs `yt-dlp -U` with a 2 minute timeout via `ytdlp.New()` (`download.go:58–67`, `pkg/ytdlp/client.go:397–401`). `ytdlp.New()` uses PATH name `yt-dlp`, not `YTDLP_PATH`. The job client then sets `Path` to `YTDLP_PATH`.
- `RecoverStuckDownloadJobs`: every `processing` row with `finish_partial=false` back to `queued`, pid cleared. Attempts are not reset (`job_queries.sql:419–430`).
- `ReleasePartialFinishDownloads`: `processing` and `finish_partial` keep status, pid set NULL so the orphan loop can archive without launching yt-dlp (`job_queries.sql:432–439`).
- Listen: `db.RunListenLoop` on channel `download_jobs` (`download.go:98–100`, `internal/db/listen.go:31–51`). Payload is ignored. Any notification wakes workers. The trigger is **AFTER INSERT only** (`internal/db/sql/migrations/00005_jobs.sql:62–65`), so a retry (`UPDATE` to `queued`) does not notify. Workers also wake every `idlePoll` = 30s (`download.go:36` and `:190–195`).
- Workers: always starts `maxWorkers` = 32 goroutines (`download.go:35` and `:107–109`). `runtimecfg.WaitWorker(ctx, "downloads.workers", index)` parks slots whose index is `>=` the live setting (`internal/runtimecfg/settings.go:92` and `:472–480`). Setting key `downloads.workers`, env `DOWNLOAD_WORKERS`, default 2, clamp 1–32. `Start` also uses 2 when `Int` returns `<= 0` (`download.go:102–105`), but the gate is the setting, and the loop still launches 32 goroutines.
- Claim: `DequeueDownloadJob` (`job_queries.sql:151–185`). In one statement, up to 100 queued rows with `attempts>=5` are marked `failed` (`last_error` gains `attempt cap reached before claim`). Then one queued row with `attempts<5` is locked `FOR UPDATE SKIP LOCKED` and set to `processing`, `attempts=attempts+1`, `started_at` if null. Order: `playlist` and `metadata-catalog` first (0), other kinds including `video`, `comments`, `live-chat` (1), `metadata` last (2), then `created_at`. No priority column.

A clean yt-dlp failure calls `MarkDownloadJobFailed` and **does not requeue** (`download.go:167–186`, `job_queries.sql:200–209`). The row stays `failed` until `POST /api/jobs/:id/retry`. The attempt counter only climbs when a `processing` row is recovered to `queued` (crash or restart) and claimed again, or when a retry resets it to 0 and later claims increment it. Five claims without a success fail the row on the next dequeue before it is claimed.

Cancellation watch: `runWithDownloadCancellation` polls `GetDownloadJobStatus` every 3s and on event `download_job_cancelled` (`internal/download/cancel.go:135–167`). The cancel trigger notifies channel `download_job_cancelled` (`00174_cancel_download_jobs.sql:7–18`). The worker's in-memory subscriber is `events.Default`, not that Postgres channel; the 3s poll is what observes the row. If the job is cancelled, the spool is removed unless the process group will not die (`download.go:158–165`). `MarkDownloadJobFailed` requires `status='processing'`, so a cancel that already won does not get overwritten as `failed`.

---

## 4. yt-dlp argv

Every `Client.exec` / `execWithEnv` prefixes the per-call args (`pkg/ytdlp/client.go:174–200`):

| Group | Flags | Where |
| --- | --- | --- |
| Client extras | `Client.ExtraArgs`. Job client copies the shared client, which `Start` leaves empty. | `client.go:175`, `download.go:145–147` |
| Log streaming | `--newline` when `LogCallback != nil`. Media download also adds `--newline` itself, so it appears twice. | `client.go:176–179`, `download.go:51` |
| Impersonation | `--impersonate chrome`. No `--user-agent`. The impersonate profile owns the User-Agent so it stays consistent with the TLS and client-hint fingerprint. | `client.go:182` |
| User-Agent value | Used by Rewind's own HTTP clients, not by yt-dlp. Context value, else `useragent.Configure`, else env `USER_AGENT`, else `Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/157.0.0.0 Safari/537.36` | `pkg/useragent/useragent.go:15` and `:32–50` |
| Cookies | `--cookies {os temp}/ytdlp-cookies-*.txt` because `EnableCookieJar=true` even when the user has no cookies. Empty jar is the Netscape header only. File is deleted after the process. Updated jar is written back encrypted via `InsertCookie`. | `download.go:232–240`, `client.go:189–198` and `:250–262`, `download.go:581–686` |
| Not set anywhere in `pkg/ytdlp` or `internal/download` | `--sponsorblock-*`, `--limit-rate`, `--retries`, `--fragment-retries`, `--concurrent-fragments`, `--cookies-from-browser`, `--proxy`, `--write-description`, `--embed-chapters`, `--write-comments` on the media download | repo search of those flags |

### 4.1 Media download (`kind=video`, `refresh=false`)

`processDownloadJob` (`download.go:335–393`) then `(*Client).Download` (`pkg/ytdlp/download.go:19–60`).

Before the file download, a probe: `GetInfo(url, "--no-playlist")` which is `--dump-single-json --skip-download --no-write-comments --no-playlist` plus the global prefix (`client.go:364–373`, `download.go:352`). Probe failure logs and continues as VOD. `CurrentlyLive` is `is_live` or `live_status` `is_live` / `is_upcoming`. `post_live` and `was_live` are VOD (`client.go:338–351`).

Live-shaped if the probe is live, or `extra_args` contained `--live-from-start` / `--no-live-from-start` / `--wait-for-video`, or `--rewind-media-url` was set (`download.go:359–360`). `--rewind-media-url` is stripped and becomes the download URL; the page URL is kept for a later info dump (`pkg/ytdlp/download.go:117–132`).

Height cap: `GetMaxDownloadHeight` reads `instance_settings.max_download_height` (`internal/db/sql/queries/instance_settings_queries.sql:5–7`). `<=0` or a missing column means no cap. Stored on `Client.MaxHeight`.

`Download` argv after the global prefix (`pkg/ytdlp/download.go:31–60`):

```
-o {destDir}/%(extractor)s_%(id).48B_%(media_type)s.%(ext)s
# omitted when Client.Live:
--remux-video mp4 --fixup force
--write-info-json
--no-write-comments
--write-thumbnail
--write-subs
--write-auto-subs
--sub-lang en.*
--progress
--progress-delta 5
--newline
--no-colors
--no-video-multistreams
--no-audio-multistreams
--format {formatSelector}
# then processDownloadJob downloadArgs:
--no-playlist
# if live-shaped, LiveDownloadArgs:
--live-from-start | --no-live-from-start
--downloader m3u8:ffmpeg
--hls-use-mpegts
--skip-unavailable-fragments
# plus --wait-for-video N when the job asked for a wait
# then leftover extra_args, including a format job's -f
{url}
```

`formatSelector` (`download.go:185–200`):

- VOD, no cap: `bestvideo[format_id!*=timeline]+bestaudio/best`
- VOD, cap N: `bestvideo[height<=N][format_id!*=timeline]+bestaudio/best[height<=N]/worst`
- Live, no cap: `best`
- Live, cap N: `best[height<=N]/worst`

The timeline guard is so Rumble's `timeline-*` preview does not win `bestvideo`. A format-specific job appends `-f {ids}/best` **after** `--format`, so yt-dlp sees both. Rewind does not document which one yt-dlp keeps; the later `-f` is the one the format handler intends (`download_format.go:55–63`).

Live from-start (`internal/download/download.go:567–578`): if the job is live-shaped and did not pass `--no-live-from-start` (`ForceEdge`), `FromStart` is forced true even when the caller did not pass `--live-from-start`. `LiveDownloadArgs` (`pkg/ytdlp/download.go:99–114`) then emits `--live-from-start` or `--no-live-from-start`, `--downloader m3u8:ffmpeg`, `--hls-use-mpegts`, `--skip-unavailable-fragments`, and `--wait-for-video` when wait `> 0`. Comment in that function: Kick from-start formats already set ffmpeg `-live_start_index 0`; this argv does not add a second `--downloader-args`.

VOD vs live in the Go wrapper:

- VOD adds `--remux-video mp4 --fixup force`. Live omits them so a growing mpegts is not remuxed only at process exit (`download.go:33–39`).
- Live format is a single muxed `best`, not `bestvideo+bestaudio` (`download.go:167–168`).
- Live starts `watchGrowingDownload` (`download.go:385–390`). VOD does not.
- Both still request info JSON, thumbnail, English subs, and `--no-write-comments`.

Env only on the media `Download` call, and only when `archived_by` is a valid UUID (`download.go:217–229` and `pkg/ytdlp/download.go:64–75`):

- `REWIND_SEGMENT_CACHE={spool}/segments/{user-uuid}`
- `REWIND_LOCAL_RANGES={that}/local-ranges.json`

`ytdlpCommandEnv` strips any ambient copies of those two variables (`client.go:299–309`). Metadata, subtitle, comment, and probe commands do not get them (`download.go:223–224`).

Rewind installs `docker/ytdlp/segment_capture.py` into the pinned yt-dlp package with `docker/ytdlp/install_segment_capture.py`. Live HLS uses `SegmentCaptureFD` when `REWIND_SEGMENT_CACHE` is set. Each user has separate directories keyed by broadcast and rendition. Each contains `segments/`, `manifest.json`, `manifest.journal` and `manifest.lock`.

If a Kick DVR disconnects before its last fragments, the worker checks for the matching completed replay on the same claim. If the replay is still unavailable after retries, retry the original job in the UI or with `retry_download`. Restart recovery uses the same checkpoint. A subsequent broadcast on the channel cannot supply the tail.

For an assembled Kick DVR, `KickVODFD` checks the user, broadcast, rendition, full byte-range timeline, saved output and receipt. An unchanged checkpoint needs only boundary reads. It fetches missing ranges beyond that checkpoint, reuses any later cached ranges and appends contiguous verified bytes. A mismatched timeline, ambiguous native checkpoint, invalid range or gap over 256 MiB stops automatic tail repair. The original part is renamed into `downloads/{job-uuid}/recording/` on completion. Ingest remuxes on the archive volume. The player and final caption interval can use the newly completed DVR while this runs. Look for `Kick DVR tail` in the job log and `dvr.tail.publish` in ClickStack. A new independent VOD job has no parent receipt.

The Fourthwall extractor in `docker/ytdlp/fourthwall.py` ships in `yt_dlp_plugins/extractor/` (`rewind.Dockerfile`). It handles `/supporters/videos/{id-or-slug}`, `/supporters/live_streams/{id-or-slug}`, and `/supporters/video_embeds/{id-or-slug}` on membership sites such as `benavery.live`. A logged-out catalog link under `/supporters/payments/checkout/posts/{id}` resolves to the matching episode route. The catalog itself, `/supporters/videos`, is a playlist.

Rewind passes the membership cookie jar through `--cookies`. A locked page stops extraction. Mux videos use the playback ID as the archive ID. A `stream-type="live"` player is live and a finished `/live_streams/` archive is marked `was_live`. For embedded YouTube and Vimeo players, yt-dlp uses the provider’s extractor and video ID while retaining the Fourthwall episode URL and title.

After a media-url download, a second `DumpInfoJSON` of the **page** URL writes `{dest}/page.info.json` (`download.go:431–437`). `firstInfoJSON` prefers `page.info.json` over the first `*.info.json` glob match (`internal/download/partial.go:111–125`).

### 4.2 Refresh job (`refresh=true`, still `kind=video`)

No media download (`download.go:306–329`):

- `DumpInfoJSON` → `{dest}/refresh.info.json`. Underlying GetInfo flags: `--dump-single-json --skip-download --no-write-comments --no-playlist`.
- `WriteThumbnail`: `--skip-download --write-thumbnail -o {dest}/%(extractor)s_%(id)s.%(ext)s` (`pkg/ytdlp/metadata.go:66–84`). Failure is a warning.
- `WriteSubtitles`: `--skip-download --write-subs --write-auto-subs --sub-lang en.* --sub-format vtt -o {dest}/%(extractor)s_%(id)s.%(ext)s` (`metadata.go:96–118`). Failure writes `{dest}/subtitle-fetch.error` mode `0600` (`internal/download/metadata.go:19–36`) and continues.
- Then the shared success path inserts `ingest_jobs`.

No `RateLimitArgs` on this path. No `--remux-video`.

### 4.3 Metadata job (`kind=metadata`)

`processMetadataJob` (`metadata.go:99–137`). Non-http(s) sources (`upload://`, `stream://`, others) do not call yt-dlp; the video is marked `subtitle_state=unavailable` when a row exists, and the job returns an error so the worker marks it failed (`metadata.go:140–158`, `metadata_refresh.go:301–306`).

Http(s):

```
# DumpInfoJSON to {dest}/metadata.info.json
--dump-single-json --skip-download --no-write-comments --no-playlist
--sleep-requests 1.5 --sleep-interval 2 --max-sleep-interval 8
# WriteThumbnail and WriteSubtitles, same rate-limit args, templates without media_type
```

`RateLimitArgs` is `pkg/ytdlp/client.go:356–361`. Thumbnail or subtitle failure does not fail the job. Success inserts `ingest_jobs`.

### 4.4 Playlist, watch, metadata-catalog, catalog crawl

`listFlat` (`pkg/ytdlp/playlist.go:74–86`): `--flat-playlist --dump-single-json --skip-download` plus extras, JSON on stdout, no spool files.

- Playlist expansion: `--playlist-end 5000` (`playlist.go:40`).
- Watch: `ListChannelVideos` adds `--playlist-end {100 or 5000}` and may issue one more flat call per unresolved channel tab, max 6 tabs (`playlist.go:218–231`, `watch.go:36–39`).
- Metadata catalog: `RateLimitArgs` plus `--playlist-end 400` (`metadata.go:43`).
- Catalog crawl page: `RateLimitArgs` plus `--playlist-start` / `--playlist-end` from the crawl request (`catalog.go:82–86`). Rumble sleeps 12–18s before the call; others 0.5–2s (`catalog.go:71–76`). No cookies are loaded on the crawl client (`catalog.go:43–44` constructs a bare `ytdlp.New()`).

### 4.5 Manual comments and live chat

No spool directory.

Comments (`manual_comments.go:33–44`), 3 minute timeout:

```
--dump-single-json --skip-download --no-write-comments
--no-playlist --write-comments
--extractor-args youtube:max_comments=4000,all,all,8
{videos.src}
```

`--no-write-comments` is in the GetInfo base list; `--write-comments` is appended after it (`client.go:371–372`). Rewind does not run yt-dlp in this repo to prove last-flag wins. `comments.IngestFromInfoJSON` reads the JSON stdout. Success is `MarkDownloadJobSucceeded` with **nil spool and nil info path** (`manual_comments.go:52`). **No `ingest_jobs` row.**

Live chat (`internal/download/catalog_chat.go:28–66`): temp dir `rewind-catalog-chat-*` (OS temp, removed after), GetInfo plus `--skip-download --no-playlist --write-subs --sub-lang live_chat -o {temp}/%(id)s.%(ext)s`. Chat JSON is ingested with `comments.IngestLiveChatJSON`. Same success mark, no ingest job.

### 4.6 Side loops that fetch bytes inside the download role

| Loop | Interval | Network | Writes |
| --- | --- | --- | --- |
| `metadataRefreshLoop` | first wait 30s, then every 5 min, batch 3, 3s between videos (`metadata_refresh.go:24–27` and `:34–78`) | `GetInfo` = `--dump-single-json --skip-download --no-write-comments` on `videos.src`. Cookies if the archivist has them. Kick livestream URLs may probe a VOD URL first (`metadata_refresh.go:107–141`). | `videos` title, description, tags, counts, uploader, `info`, availability. Channel link harvest. **Does not** call `--write-comments` and does not insert `download_jobs`. The function comment at lines 30–32 says it refreshes comments; the body does not. Claim SQL stamps `metadata_refreshed_at` for 7 days, or 30 minutes for recent Kick live URLs (`video_queries.sql:412–450`). |
| `catalogCrawlLoop` | 5s when idle (`catalog.go:30–35`) | Flat playlist JSON, rate-limit sleeps. | `catalog_crawls` progress, optional `videos` stat upsert, metadata `download_jobs`. |
| `subtitleBackfillLoop` | 10 min (`catalog.go:167`) | None in the loop. Inserts metadata jobs. | `download_jobs`. |
| `watchSchedulerLoop` | 15s (`watch.go:31` and `:46`) | None. Inserts playlist scan jobs. | `download_jobs`, `watched_channels.next_scan_at`. |
| `partialFinishLoop` | 2s (`stop.go:70–103`) | None. Archives a kept spool whose pid is NULL. | May mark succeeded and insert `ingest_jobs` (`stop.go:106–123`). |
| `cancelledDownloadCleanupLoop` | 2 min (`cancel.go:115–124`) | None. | Deletes `{spool}/downloads/{id}` or records why it could not. |
| `downloadSpoolVacuumLoop` | first after 1 min, then hourly (`spool_vacuum.go:17–29`) | None. | Removes spool dirs older than 24h only when the blob plugin is local disk, the video is a finished file, and the full ingest succeeded (`download_spool_queries.sql:1–18`). |
| `watchGrowingDownload` | Every 5s during a live download | Checks for new playable media and schedules transcription independently. | Publishes HLS or MP4, records `videos.playable_through` and saves the transcription queue cursor in `live-slices.json`. Enqueues live transcription jobs. |
| Startup `yt-dlp -U` | once | yt-dlp update. | None in spool. |
| `fetchAndIngestComments` | not started | would be GetInfo plus `--write-comments` | dead code (`comment_catchup.go:17–18`). |

`noteDownloadFailed` (`fail_event.go:15–21`) writes a `video.download_failed` clip-ready event only for `kind` blank or `video`. Playlist and metadata failures do not.

Free-space gate before a job: `storage.spool_min_free_bytes` / `storage.spool_min_free_percent` on the spool, and the same pair for `DOWNLOADS_DIR` defaulting to `/downloads` (`download.go:471–478`).

---

### 4.7 Measuring live progress

The job log reports two media times. `captured` sums the playlist durations of consecutive fragments saved to the spool. `Playable through` measures what the player can seek to. Both are positions in the recording. Compare them to find a publishing delay. Check completed transcription ranges separately because the latest window can finish before older gaps.

For MPEG-TS HLS captures with a segment receipt, `internal/livedvr` reads the scoped manifest and complete journal entries. It verifies and appends each new consecutive fragment to `{video-id}.live-{job-id}.ts` in the video directory. The publisher syncs the data before replacing the adjacent EVENT playlist. The authenticated stream endpoint serves the playlist and byte ranges from that same file. Watch and Cut load HLS on demand. ML reads the local TS directly. During capture, allow room for a growing preview on the archive volume. Ingest prepares the final MP4 once, checks its coverage and switches playback and ingest state together. The derived preview is removed after the archive hash is available.

On restart, the downloader checks the receipt identity and output length. When the file stamp matches, it verifies the first and last fragments. Older receipts use the output and receipt modification times. A changed file or unacknowledged tail requires full verification. A torn fragment is preserved and rejected. The preview can resume from its existing playlist after checking the file, byte ranges and boundary fragments. These shortcuts do not detect arbitrary interior damage that leaves the file metadata unchanged.

During normal refreshes, the downloader trusts the committed prefix and checks new fragments. On resume it compares the recording identity, receipt, file stamp and byte count. For an unchanged prefix it verifies the first and last fragments. A changed stamp or extra tail requires reading the saved bytes. A mismatch stops reuse. The fast path assumes the spool is managed by Rewind. It cannot detect an interior edit that preserves the file stamp and length. The DVR publisher separately checks its saved playlist and boundary fragments before reusing the preview.

Other captures retain the snapshot/remux workflow in `internal/download/playable.go`, with a 30–180 second delay after each remux. FFmpeg reads a bounded packet-aligned range for MPEG-TS and reserves space for the MP4 index. If that fails, the publisher uses a temporary snapshot and faststart.

The scheduler in `internal/download/live_slices.go` records queued ranges in `live-slices.json`. A backlog of at least four minutes triggers a second cursor for recent audio. The latest complete 30-second window gets priority 5. Intervening five-second ticks fill the gap in ranges of up to 120 seconds at priority 6. A tick skips backfill if a live range is already waiting for this video, since the worker can promote queued jobs to the same priority. Once the ranges meet, the scheduler returns to one cursor. Read `video_transcripts.coverage` for completed ranges.

If the HLS downloader reports that a connection dropped or timed out and it retained the verified cache, Rewind retries after 2, 4, 8 and 16 seconds. A run of ten minutes resets the retry budget. An interrupted DVR keeps its playlist open for resume. A gap or a changed recording identity still stops capture.

## 5. Spool files

Job directory: `{SPOOL_DIR or /spool}/downloads/{job-uuid}/` (`download.go:45–50` and `:297`).

Created for `kind=video` (including refresh) and `kind=metadata`. Not created for playlist, metadata-catalog, comments, or live-chat.

| Name | Who writes it | When |
| --- | --- | --- |
| `%(extractor)s_%(id).48B_%(media_type)s.%(ext)s` | yt-dlp `-o` on media download | `%(id).48B` keeps 48 bytes of the id. A generic id is the media URL, token included, and the info.json name has to fit in 255 bytes. VOD ext becomes mp4 when `--remux-video mp4` runs. Live stays the container ffmpeg writes (mpegts flags are on). |
| Same stem `.info.json` | yt-dlp `--write-info-json` | Media download. The stem includes `media_type` and the capped id. |
| Thumbnail next to that template | `--write-thumbnail` | Media download. Extension is whatever yt-dlp picks (not forced). |
| Subtitles next to that template | `--write-subs --write-auto-subs --sub-lang en.*` | Media download. `--sub-format` is **not** set on this path, so the extension is yt-dlp's default for the track (often `.vtt`). Language is a filename infix such as `en` or `en-US`, not hardcoded. |
| `*.part` and a promoted final name | yt-dlp while running; `salvagePartialCapture` renames the largest `*.part` onto its final name and moves other video files to `*.aside` | Stop-and-keep (`partial.go:20–56`). Video extensions recognized: mp4, mkv, webm, avi, mov, flv, wmv, mpg, mpeg, m4v, ts, mts, m2ts, vob, 3gp, ogv, divx, asf, f4v, rm, rmvb (`partial.go:99–108`). Files under 1024 bytes are ignored. |
| `page.info.json` | Go `DumpInfoJSON` of the page URL | `--rewind-media-url` downloads, and stop-and-keep if no `*.info.json` exists (`download.go:431–447`). |
| `refresh.info.json` | Go `DumpInfoJSON` | `refresh=true` (`download.go:307`). |
| `metadata.info.json` | Go `DumpInfoJSON` | `kind=metadata` (`metadata.go:106`). |
| `%(extractor)s_%(id).48B.%(ext)s` thumbnail and `*.vtt` | `WriteThumbnail` / `WriteSubtitles` / `WriteComments` | Refresh and metadata jobs. Different template from the media download (no `media_type`). The id cap is the same. Subtitles forced `--sub-format vtt`. |
| `subtitle-fetch.error` | Go, mode 0600 | Subtitle fetch failed on refresh or metadata. Up to 4000 runes (`metadata.go:25–36`). |
| `live-slices.json` | Go | `queued_until` records contiguous queued seconds. During catch-up, `edge_start` and `edge_end` track the separate interval of recent audio. |
| Duration patched into every `*.info.json` | `stampCapturedDuration` | Stop-and-keep and a kept live finish. Sets JSON `duration` from ffprobe. Does not clear `is_live` (`partial.go:138–140` and `:189–196`). |

Not in the job spool:

- Cookies: OS temp `ytdlp-cookies-*.txt`.
- HLS segment cache: `{spool}/segments/{user-uuid}/{sha256}/segments/` plus manifest files, only if the patched live HLS downloader runs.
- Playable master: `{blob video dir}/{video-id}.video.mp4`, not under `/spool`.
- Manual live chat: OS temp `rewind-catalog-chat-*`, deleted before the job is marked succeeded.
- Uploads: `/downloads/.upload-spool/{id}/{id}.info.json` plus the uploaded file. Those rows never reach this worker.

`MarkDownloadJobSucceeded` stores `spool_dir` and `info_json_path` only while `status` is still `processing` (`job_queries.sql:187–198`).

---

## 6. Ingest insert, failure, retry, stop-and-keep

Success path for video (including refresh) and metadata (`download.go:463–467`, `metadata.go:133–136`):

1. `markDownloadSucceeded` → `MarkDownloadJobSucceeded`. If the row is no longer `processing`, a `cancelled` status returns `ErrDownloadCancelled` and does not insert ingest (`cancel.go:174–188`).
2. `ingest.EnqueueForDownload` (`internal/ingest/enqueue_source.go:37–67`). For `x.com` / `twitter.com` only, `FindIngestJobByNormalizedURL` can return an existing ingest row for the same normalized URL and kind. Every other host goes straight to `EnqueueIngestJob`.
3. `EnqueueIngestJob` (`job_queries.sql:211–235`) inserts `ingest_jobs (download_job_id, video_id, status='queued')` copying `download_jobs.video_id`. For a normal VOD that column is still null, so the unique index does not apply (`00138_ingest_job_progress.sql:39–42` requires `video_id IS NOT NULL`). If `video_id` is already set (live capture linked it), a second active full ingest (`scope_key=''`, status queued or processing) returns the existing row instead of inserting.

`pg_notify('ingest_jobs', id)` fires on insert (`00005_jobs.sql:52–70`). The download role does not claim ingest jobs.

During a media download, `downloadWithRecovery` in `internal/download/media_retry.go` handles two errors before the worker marks the job failed. A page timeout gets one retry after two seconds with a 45-second socket timeout. A subtitle HTTP error or timeout gets one retry with subtitle requests disabled. A video without a transcript remains eligible for subtitle backfill. Both retries retain the same job, spool, format selection and storage budget. A media HTTP 429 still fails the download.

Failure (`download.go:396–410` and `:167–186`):

- Context cancelled (user cancel or process shutdown): return `ctx.Err()`. Cancel path cleans the spool. Shutdown does not mark `failed` when the outer ctx is already done (`fail_event.go:16` returns on `ctx.Err()`). The failed-mark still runs if `ctx` is the request ctx that was not cancelled; a shutdown `ctx.Err()` on the worker's outer context is separate from the job ctx.
- yt-dlp error, not stop-and-keep, and `partialCaptureIncomplete`: if source duration is known and more than 120s longer than the prefix, or the probed file has video and no audio, the error is returned and the job is marked `failed`. The partial file is left in the spool (`partial_capture.go:9–20`, `download.go:401–404`). Unknown duration and unknown audio do not take this branch.
- Other yt-dlp errors: `finishOpenDownload` best-effort (playable remux + `CloseVideoIngest` if a video id exists), then the error fails the job. No `ingest_jobs` row, because `EnqueueForDownload` is only after `markDownloadSucceeded`.
- `MarkDownloadJobFailed` sets `failed`, `finished_at`, clears pid, stores `last_error`. It does not delete the spool.

Stop-and-keep (`finish.go`, `stop.go`, `download.go:378–429`):

- `finish_partial=true` on a processing non-refresh video job. Pid `NULL` is stored as `-2` so the orphan loop does not grab the directory while yt-dlp is still writing (`job_queries.sql:441–443`).
- `watchFinishRequest` sends `SIGINT` to each new yt-dlp pid once per second (`stop.go:20–36` and `:42–62`). SIGINT is intentional; the comment says SIGTERM would skip yt-dlp's "finish the file" path.
- If yt-dlp then exits 0, the normal success path runs, with `stampCapturedDuration` when keep is set.
- If yt-dlp exits non-zero and keep is set, `prepareKeptSpool` promotes the `.part` file. Failure of that returns the error and marks the job failed after another `finishOpenDownload`.
- `finishOpenDownload` publishes a faststart prefix and closes ingest (`playable.go:507–513`). Successful incremental captures hand off to ingest for finalization. Other live jobs and failed downloads that retain their capture still call this helper (`download.go:426–428`).
- If the downloader restarts mid-keep, `ReleasePartialFinishDownloads` clears the pid and `partialFinishLoop` claims `processing AND finish_partial AND process_pid IS NULL`, sets pid `-1`, promotes the spool, marks succeeded, and inserts `ingest_jobs` (`stop.go:70–123`). A failed job with no video can be reopened into that state by `POST /api/jobs/:id/finish`.
- `RecoverStuckDownloadJobs` will not requeue `finish_partial` rows (`job_queries.sql:419–423`).

Playlist and metadata-catalog parents succeed with `CompletePlaylistJob` and no ingest row. Their children are separate jobs.

Manual comment and live-chat success does not insert `ingest_jobs`.

Retry of `failed` sets `queued` and `attempts=0` but does not notify `download_jobs` (insert-only trigger). A worker picks it up on the 30s poll, or sooner if some other insert wakes the channel.

---

## 7. `download_jobs.status`

Enum `job_status`: `queued`, `processing`, `succeeded`, `failed` (`internal/db/sql/migrations/00002_types.sql:15`) plus `cancelled` (`00174_cancel_download_jobs.sql:2`).

| Status | Set by | Code |
| --- | --- | --- |
| `queued` | Default on every insert listed in section 2. | `job_queries.sql` inserts, `catalog_crawl_queries.sql:103–114`, `watched_channel_queries.sql:127`, `manual_comment_queries.sql:3`. |
| `queued` | Restart recovery of a non-kept `processing` row. Attempts kept. | `RecoverStuckDownloadJobs`, `job_queries.sql:425–430`, called `download.go:80`. |
| `queued` | Explicit retry of `failed` only. Attempts zeroed, errors and timestamps cleared. | `RetryDownloadJob`, `job_queries.sql:408–417`, `retry.go:78`. |
| `processing` | Claim. `attempts` increments. | `DequeueDownloadJob`, `job_queries.sql:179–185`. |
| `processing` | Reopen a `failed` video (not refresh, `video_id` null) for stop-and-keep. | `ReopenFailedDownloadForFinish`, `job_queries.sql:459–470`, `finish.go:52`. |
| `succeeded` | Media, refresh, or metadata finished and this worker still owns `processing`. Stores spool and info path, clears `last_error` and pid. | `MarkDownloadJobSucceeded`, `job_queries.sql:189–198`. |
| `succeeded` | Playlist, watch scan, or metadata-catalog parent after fan-out. Sets `batch_total` / `batch_label`. No spool. | `CompletePlaylistJob`, `job_queries.sql:651–661`. |
| `succeeded` | Upload and asset regen inserts. Never claimed. | `job_queries.sql:528–546` and `:583–586`. |
| `succeeded` | Orphan stop-and-keep archive. | `archiveKeptDownload`, `stop.go:115–122`. |
| `failed` | Worker after `processDownloadJob` returns an error, only if status is still `processing`. | `MarkDownloadJobFailed`, `job_queries.sql:202–209`, `download.go:183`. |
| `failed` | Queued row already at `attempts>=5`, before claim. | `DequeueDownloadJob` exhausted CTE, `job_queries.sql:156–165`. |
| `failed` | Orphan keep archive could not be ingested. | `partialFinishLoop`, `stop.go:86–87`. |
| `cancelled` | User cancel of `queued` or `processing` while `finish_partial` is false. | `RequestDownloadCancellation`, `download_cancel_queries.sql:4–14`, `cancel.go:47`. |

`finish_partial` is not a status. A kept capture stays `processing` until the spool is marked succeeded or failed. `archived` is a soft-delete flag (`job_queries.sql:505–509`), not a job status. Watch scans with nothing new also call `ArchiveJob` after success (`watch.go:285–286`).

Pid side values while status stays `processing`: real pid, heartbeat every 30s of progress logs (`download.go:247–252`); `-2` when stop-and-keep is requested and pid was null; `-1` while `partialFinishLoop` owns the row (`job_queries.sql:441–443` and `:472–476`).

---

## 8. Not verified

- No yt-dlp process was executed. Flag order is what Go passes. Whether a later `-f` replaces `--format`, and whether a later `--write-comments` replaces `--no-write-comments`, is yt-dlp's parser, not a Rewind assertion beyond the argv construction.
- No database was queried. Trigger and index behavior is from migrations `00005_jobs.sql`, `00055_download_job_dedupe.sql`, `00119_download_finish_partial.sql`, `00138_ingest_job_progress.sql`, and `00174_cancel_download_jobs.sql`.
- The segment-capture downloader is source under `docker/ytdlp/` plus an installer. This audit did not open an image or `/usr/local/bin/yt-dlp` to prove the patch is compiled into the binary the role runs.
- `events.Default` cancel wake versus the Postgres channel `download_job_cancelled`: the worker polls status every 3s regardless (`cancel.go:135–153`). Whether the in-process bus also fires on that notify was not traced past the SQL trigger.
- Wiki pages were not used. `Agents.md` points at `http://localhost:9115/wiki/docs/...`. This report is the Go and SQL only.
- Upload spool layout beyond `upload.go` / `tus.go` (the video filename beside `{id}.info.json`) was not fully expanded; those jobs skip yt-dlp.
- Child video inserts have no `dedupe_key`. Two playlist expansions can insert two queued rows for the same URL. That is what the SQL does; whether ingest collapses them later is outside this path except for the x.com lookup in `EnqueueForDownload`.
