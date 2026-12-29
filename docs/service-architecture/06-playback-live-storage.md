# Serve, live, and stored-byte read paths

Read-only audit of the Rewind source. Scope is playback and other HTTP reads of bytes that are already stored, blob keys, Range behavior, live/SFU, the browser-extension URL submit path, disk mounts, and Postgres job NOTIFY. yt-dlp argv and ingest internals are out of scope except where a stored file is handed to HTTP or a live URL becomes a `download_jobs` row.

OSS blob keys are slash paths, not OS paths. `plugin.VideoKey` is `videoID + "/" + name` (`pkg/plugin/plugin.go:244-247`). The Blob comment states the OSS layout `"{videoID}/{filename}"` and that private plugins may prefix a tenant (`pkg/plugin/plugin.go:81-83`). Local disk maps that key 1:1 under `DOWNLOADS_DIR` (`pkg/plugin/builtin/disk.go:14-33`, `builtin.Defaults` at `pkg/plugin/builtin/defaults.go:12-24`). `PublicURL` on the disk blob is empty (`disk.go:107-108`), so the app streams the file. A non-empty `PublicURL` is a 302 to that URL for 15 minutes (`cmd/web/handlers/api/fileserver/blob.go:14-30`).

Master candidates are `{videoID}/{videoID}.video.{mp4,webm,mkv,mov,avi}` (`pkg/plugin/media.go:14-29`).

## Clips while recording

After the download finishes, queued or running media ingest keeps the DVR available until the fast-start MP4 passes verification. Asset catch-up waits for the media ingest to finish hashing. Full context generation waits for final speaker turns when provisional results belong to the DVR.

For slow Windows container mounts, the optional host command `python scripts/stage-dvr.py <job-directory>/recording <archive-directory>/<video-uuid>` can prepare a fast-start copy from a closed DVR. Both folders must refer to the same capture and the archive volume needs room for the MP4. The helper checks source samples and stream metadata and publishes a ready file. Ingest checks for it before starting a remux on the next attempt. It never replaces a running conversion by itself.

Watch uses the published duration immediately, even before the first frame loads. A pending seek takes precedence over saved position. The loading indicator distinguishes playlist, frame and buffering waits. Verify a blocked initial request with `node scripts/check-dvr-browser.cjs <path-to-live-ts>`. The recording needs its adjacent EVENT playlist. This test uses a local browser and intercepts requests.

The transcript progress stream remains open between ASR jobs. A contiguous append updates the index with an overlapping tail. Reconnects, speaker changes and repaired gaps refresh the full index. Watch maintains a small text track around the playhead independently of the video buffer. The audio panel refreshes while visible.

Live diarization prioritizes the newest complete 150 seconds, with up to 15 seconds of overlapping audio for matching. Speaker labels are provisional, scoped to the recording. The worker saves coverage even for silence. Context generation uses completed five-minute transcript intervals, preferring matching speaker evidence. After another five minutes it can proceed on transcript alone. Review the suggested moments before setting clip boundaries. Full-file enrichment runs after ingestion closes.

On startup and once a minute, the ML worker checks open recordings with an active download for missing speaker or context work. This lets processing resume during a replay handoff even when no new captions arrive. The check respects paused jobs and works independently of archive catch-up.

When a word falls across a slice boundary, the transcript keeps its source timestamps. The display cue expands to include it once the neighboring audio is covered. Word alignment can read a short excerpt of the existing mono 16 kHz PCM cache when its source path, size, modification time and duration match. A missing or stale cache falls back to extracting the excerpt from the archive.

For a closed DVR recording, the context worker waits for final speaker coverage. It resumes published chunks and defers scoring provisional short clips until the full timeline is reconciled. Completed live jobs identify a DVR recording even if its provisional windows were cleared. Face indexing samples up to four shots concurrently and commits each ordered batch with its resume position.

For a local DVR source, clip exports and frame inspection read the matching preview directly. Live bounds use `playable_through` even if an earlier snapshot left a shorter duration. Remote storage retains the existing scoped media resolver.

## Stored file to browser

```mermaid
flowchart LR
  subgraph disk ["Local disk or remote blob"]
    D["DOWNLOADS_DIR / videoID / name"]
    E["EXPORTS_DIR clips and stitch"]
    S["SPOOL_DIR temp master only"]
  end
  subgraph http ["rewind web :8080"]
    R["RequireVideo or session or note capability"]
    K["VideoKey or stored video_path"]
    O["Blob.Open or os.Open"]
    SC["http.ServeContent Range"]
    RED["302 PublicURL if set"]
  end
  B["Browser player"]
  D --> K --> R --> O
  O --> SC --> B
  O --> RED --> B
  E --> SC
  S -.->|"MasterSource copies remote master only"| D
```

`http.ServeContent` is what honors `Range` and answers `206`. Callers that set `Accept-Ranges: bytes` before it: archive stream, extra stream file, show-note program stream, stitch export stream, and remote `ServeKey`. Local `ServeDiskFileWithCache` does not set the header itself; `ServeContent` still does (`fileserver.go:153-155`). `plugin.Reader` is `io.ReadCloser` plus `io.Seeker` (`plugin.go:69-73`), which is what `ServeContent` needs. `c.File` and `c.Attachment` also go through `ServeContent`. `c.Blob` sends the whole body and does not range.

## Route table

API routes below are registered on `s.Group("/api")` unless noted (`cmd/web/internal/web/server.go:529`). Session checks are `sm.GetSession` or `RequireSessionUser` and return 401. `RequireVideo` is the tenant plus action check described in the next section.

| Method and path | Handler | What is read | Blob key or path | Range |
| --- | --- | --- | --- | --- |
| `GET /api/videos/:id/stream` | `video_api.HandleStream` `stream.go:20-64`, registered `server.go:538` | Playable master | Order in `streamKeys` (`stream.go:67-84`): `blobKey(videos.video_path)` (`stream.go:116-129`; absolute Windows path becomes `VideoKey(id, base)`; a slash key is kept as-is), then `localStoredKey` if that absolute path's basename exists as a regular file under the local blob (`stream.go:87-113`), then `MasterKeys`. First `Open` wins. | `ServeContent`. 302 if `PublicURL` is non-empty. `Cache-Control: private, no-cache`. Content-Type from extension: mp4, webm, mkv; other extensions stay `video/mp4`. |
| `GET /api/videos/:id/streams/:filename` | `HandleStreamFile` `streams.go:19-67`, `server.go:541` | One flat file under `streams/` | `{id}/streams/{base(filename)}`. `..` rejected. | Same as stream. |
| `GET /api/videos/:id/download` | `HandleDownload` `download.go:19-75`, `server.go:551` | Master only, not the stored-path fallback | First existing `MasterKeys` entry. `Content-Disposition` attachment from title plus key extension. | `ServeKey` (`blob.go:36-62`). |
| `GET /api/videos/:id/preview.mp4` | `HandlePreview` `preview.go:14-33`, `server.go:543` | Hover preview | `{id}/{id}.preview.mp4` | `ServeKey`, `ETagWeakStat`, private max-age 86400. |
| `GET /api/videos/:id/thumbnail?w=` | `HandleThumbnail` `thumbnail.go:17-43`, `server.go:542` | Archive poster | Optional `w` in `xs,sm,md,lg,xl,2xl` selects `{id}/{id}.thumbnail.{label}.jpg`, else `{id}/{id}.thumbnail.jpg` (`thumbnail.go:46-53`) | `ServeKey`, strong SHA-256 ETag. 404 text if missing. |
| `GET /api/videos/:id/seek/seek.json` | `HandleSeekManifest` `seek_manifest.go:17-40`, `server.go:544` | Seek manifest | `{id}/seek/seek.json` | `ServeKey`. Missing file returns 200 JSON `{"format":"rewind-seek-v1","levels":[]}`, not 404. |
| `GET /api/videos/:id/seek/levels/:level/seek.vtt` | `HandleSeekVTT` `seek_vtt.go:16-37`, `server.go:545` | Sprite VTT | `{id}/seek/levels/{level}/seek.vtt`. Level must match `^[a-z0-9_-]+$` (`utils.go:19`). | `ServeKey`. |
| `GET /api/videos/:id/seek/levels/:level/:sheet` | `HandleSeekSheet` `seek_sheet.go:16-41`, `server.go:546` | Sprite JPEG | `{id}/seek/levels/{level}/{sheet}`. Sheet must match `^seek-[0-9]{3}\.jpg$` (`utils.go:20`). | `ServeKey`, weak stat ETag. |
| `GET /api/videos/:id/waveform/waveform.json` | `HandleWaveformManifest` `waveform_manifest.go:14-31`, `server.go:547` | Waveform JSON | `{id}/waveform/waveform.json` | `ServeKey`, strong ETag. |
| `GET /api/videos/:id/waveform/peaks.i16` | `HandleWaveformPeaks` `waveform_peaks.go:14-31`, `server.go:548` | int16 peaks | `{id}/waveform/peaks.i16` | `ServeKey`, weak ETag, `application/octet-stream`. |
| `GET /api/videos/:id/captions.vtt` | `HandleCaptions` `captions.go:21-81`, `server.go:549` | Transcript or sidecar | Prefer `video_transcripts` rendered to VTT in memory (`captions.go:35-48`, `no-store`). If no row, try `{id}.captions.en.vtt` and `{id}.captions.und.vtt`, skipping silence-only local files, then `Blob.List(id+"/")` for `{id}.captions.*.vtt` except `*.src.vtt`. | Sidecar: `ServeKey`. DB body: `c.Blob`, no Range. |
| `GET /api/show-notes/:id/content/:videoId` | `HandleContentStream` `shownote_api/content.go:24-76`, `server.go:695` | Master for a live program | `MasterKeys` only. No session. Note must be `is_live`. Video must be referenced by a block or the workspace. If `plugin.LiveIngest()` is set, note tenant must equal video tenant (`content.go:43-45`). | `ServeContent` or 302. |
| `GET /api/clip-exports/:id/download` | `HandleDownloadExport` `clip_api/export_download.go:20-94`, `server.go:623` | Encoded clip | `clip_exports.file_path`. Encoder writes `{EXPORTS_DIR}/clips/{clipID}/{exportID}{ext}` (`internal/encode/encode.go:265-275`). Status must be `ready`. Missing file requeues and returns 410. | `c.Attachment` (Range via `ServeContent`). |
| `GET,HEAD /api/stitch/:id/stream` | `HandleStitchStream` `stitch_api/stream.go:38-129`, `server.go:793` | Ready stitch export or PNG frame | `stitch_jobs.file_path`. Encoder writes `{EXPORTS_DIR}/stitch/{jobID}{ext}` (`internal/encode/stitch.go:903-911`). Signed `kind=frame` may return an in-memory caption PNG (`stream.go:52-56`). | `ServeContent`. `Accept-Ranges: bytes`. |
| `GET,HEAD /api/stitch/:id/download` | `HandleStitchDownload` → same `handleStitchMedia(..., true)` `stream.go:42`, `server.go:790` | Same file as attachment | Same path. Updates `last_accessed`. | `ServeContent` plus `Content-Disposition`. |
| `GET /api/stitch/:id/captions?format=srt\|vtt` | `HandleStitchCaptions` `stitch_api/captions.go:19-58`, `server.go:791` | Caption sidecar | `job.FilePath + "." + format`, same directory. Job must be ready and `CaptionMode` must equal the query. | `c.File`. |
| `GET /api/stitch/:id/poster` | `HandleExportsPoster` `exports_queue_handlers.go:96-151`, `server.go:792` | Export poster PNG | Default `{EXPORTS_DIR}/stitch/{jobID}.poster.png` (`internal/encode/export_queue_poster.go:125-135`). A relative `poster_path` is joined to `EXPORTS_DIR` only if it stays inside that root. Missing file may be rendered by `EnsureExportPoster`. | `c.File`. Cache private max-age 3600. |
| `GET /api/stitch/projects/:id/assets/:assetID` | `editorAssetGet` `stitch_api/media_editor.go:89-117`, registered by `RegisterEditorMedia` `server.go:771` | Editor overlay/audio asset | Absolute `stitch_assets.path`. | `c.File`. |
| `GET /stitch/thumbnails/:tid/preview.jpg` | `thumbnail_api.handler.preview` `thumbnail.go:1461-1488`. Group is `/stitch`, not `/api` (`server.go:773`, `thumbnail.go:38-63`). | Generated JPEG, not a stored file | `Preview` / `PreviewVariant` bytes. Signed `exp`+`sig` uses `signedPreview`. | `c.Blob`, `no-store`. No Range. |
| `GET /stitch/thumbnails/:filename` | `handler.asset` `thumbnail.go:1259-1290` | Rendered thumbnail JPEG | `stitch_assets.path` for the thumbnail's asset. Filename must be `{uuid}.jpg`. | `c.File`. |
| `GET /stitch/thumbnails/:tid/renders/:filename` | `handler.historicalAsset` `thumbnail.go:1293-1367` | Historical render | Same asset path. Signed URLs check `mcp.ValidThumbnailAssetSignature` then SQL join. Session path requires the asset in render history. | `c.File`. |
| `GET /api/library/versions/:id` | `libraryVersionPNG` `library_http.go:126-141`, `server.go:774` | Library PNG | `library` version `row.Path`, must sit inside `EXPORTS_DIR` (`pathInsideExports`). | `c.File`. |
| `GET /frames/:video` and `GET /frames/project/:id` | `RegisterFrames` `frames.go:32-36`, `server.go:776` | One decoded source frame | Reads the stored master through `frames.Default.Get` (`frames.go:235-273`). Not a stored JPEG. Query `t` seconds, `w` 1..1920, `fmt` jpg or png. Signed query skips the session but still checks the signature. Session path calls `RequireVideo(..., ActionVideoRead)`. | `c.Blob` of generated JPEG or PNG. No Range. |
| `GET /api/faces/:id/preview` | `face_routes.go:203` onward, `vision_api.Register` `server.go:116` | Stored face crop | `{videoDir}/.rewind-face-previews/{24-char fingerprint}/{setUUID}-{sample}-{face}.jpg` (`internal/frames/face_preview.go:80-87`). Read by `ReadFacePreview` (`face_preview.go:62-67`). | `c.Blob` `image/jpeg`. No Range. |
| `GET /api/people/:id/representative` | `face_routes.go:162-200` | Same crop for the person's representative face | Same preview path. | `c.Blob`. |
| `GET /api/audio/:id/file` | `audio_api.HandleFile` `audio.go:36-46`, `server.go:780` | Music bed | `audiobeds.File`. Root is `AUDIO_DIR`, else `/audio` if that directory exists, else `bin/audio` (`pkg/audiobeds/audiobeds.go:24-32`). | `c.File`. |
| `GET /static/*` | `server.go:738` | UI assets | Embedded or static tree, not archive media. | Cache middleware. Not an archive path. |

`GET /api/clip-exports/:id/stream` (`server.go:622`) is export-status SSE, not the media file. `GET /api/jobs/stream`, `/exports/stream`, show-note producer/scene SSE, and `/api/extension/status/stream` are event streams, not stored bytes.

Fonts (`GET /api/fonts`, `/fonts/json`, `/fonts/catalog`) list catalog metadata. No font-file GET was found. `FONTS_DIR` is the install directory for uploaded faces.

## RequireVideo and tenant

`RequireVideo` (`cmd/web/handlers/common/video.go:38-57`):

- Actor tenant comes from `ActorFrom(c).TenantID`.
- Empty tenant: `GetVideoByID`. Non-empty: `GetVideoByIDAndTenant`. Invalid tenant UUID is not found (`video.go:27-35`).
- Then `plugin.Guards().Allow(ctx, actor, action, videoID)`. Deny is HTTP 404 `"video not found"`, same as a miss (`video.go:51-54`).
- OSS `LocalAuthz` allows any non-nil actor for non-admin actions (`pkg/plugin/builtin/auth.go:12-19`). `ActionAdmin` requires role `admin`.

`RequireVideoPreviewMetadata` (`video.go:61-89`) is the same tenant and `Allow` check with a narrower SELECT. It is used by preview metadata, not by the byte routes above.

`WithActorTenant` (`video.go:96-117`) scopes list queries. `DenyUnscopedLibrary` (`video.go:126-137`) is true when Guards are not OSS, the actor has an empty tenant, and the actor is not admin. Those lists then use a dead tenant UUID so they return nothing.

Playback routes that call `RequireVideo(..., ActionVideoRead)`: stream, stream file, thumbnail, preview, seek manifest, seek VTT, seek sheet, waveform manifest, waveform peaks, captions, download, and the session path of `/frames/:video`. The public show-note content stream does not call `RequireVideo`; it uses the live note as the capability and, when live ingest is registered, a tenant equality check.

`MasterSourceAt` (`pkg/plugin/media.go:132-150`) is the encoder/ffmpeg reader, not an HTTP handler. If `LiveIngest()` is set, the context must be tenant-scoped and the key must be `org/{tenant}/...` with at least three slash parts. That is the private-plugin key shape. OSS playback does not add that prefix.

## Live and SFU

The SFU does not record. `internal/sfu` has no file create or media write. Package comment (`server.go:1-6`): each show note is a room; peers publish camera/mic; the SFU forwards the other peers' tracks; UI state stays on the web SSE hubs.

Signaling:

- In-process role `sfu` in `pkg/rewindapp/run.go:208-210` calls `sfu.Start`. Default roles are `web,download,ingest,encode,alignment,sfu,migrate` (`run.go:36`).
- `cmd/sfu/main.go:49` is the same `sfu.Start` for a standalone process.
- HTTP listen address is `SFU_LISTEN_HOST` or `127.0.0.1`, port `SFU_PORT` or 8081 (`internal/sfu/start.go:19-40`, `internal/config/configuration.go:80`). Paths: `/signal` and `/healthz` (`server.go:168-176`).
- Compose sets `SFU_PORT: 8081` and `SFU_SIGNAL_URL: ws://127.0.0.1:8081/signal` (`docker-compose.yml:47-48`, same in `docker-compose.dev.yml:48-49` and `docker-compose.example.yml:49-50`). TCP 8081 is not published. Only `${WEBSERVER_PORT}:8080` and `40000-40100:40000-40100/udp` are (`docker-compose.yml:72-74`).
- If the `sfu` role is on and `SFU_SIGNAL_URL` is empty, `rewindapp` sets `conf.SFUSignalURL` to `ws://127.0.0.1:8081/signal` (`run.go:178-180`). The proxy reads the environment variable, not that struct field (`shownote_api/signal.go:67-69`), and falls back to the same URL.

Browser signaling is `GET /api/show-notes/:id/signal` (`server.go:678`, `signal.go:27-108`). Hosts need a session and `canEditShowNote`. `role=viewer` is allowed only while `show_notes.is_live` (`signal.go:43-54`, `112-114`). The proxy dials `{SFU_SIGNAL_URL}?room={note}&user=&username=&role=&kind=` and copies WebSocket frames both ways. `kind` is `camera` or `screen`. ICE config for the page is `GET /api/show-notes/:id/ice` (`server.go:679`), separate from media.

Media bytes:

- ICE UDP is pinned to 40000-40100 (`server.go:114-121`, `SetEphemeralUDPPortRange`). Comment: 50000-50100 is inside the Windows excluded-port block, so it is not used.
- `SFU_NAT_IP`, if set, rewrites host candidates via `SetICEAddressRewriteRules` (`server.go:122-129`). Compose passes `${SFU_NAT_IP:-}` (`docker-compose.yml:53`).
- Codecs are Pion defaults (`server.go:106-108`).
- On an inbound track, the SFU reads 1500-byte chunks and `TrackLocalStaticRTP.Write`s each RTP packet to every subscriber binding (`server.go:515-540`, `598-603`). Screen peers are publish-only (`server.go:56`).
- RTCP: Picture Loss Indication and Full Intra Request are rewritten onto the publisher SSRC and `WriteRTCP`'d back. NACK is not forwarded; the comment says Pion's sender interceptor consumes it (`server.go:606-646`).
- Signaling JSON on the socket is `offer`, `answer`, `candidate` only (`server.go:45-49`, `567-594`). The SFU is the offerer after track changes.
- `director` (`server.go:543-562`) records host presence in Postgres on a 15s ping. Viewers do not. That is not media.

What is recorded back into the archive is not SFU RTP. A live page URL becomes a `download_jobs` row. The extension (and the same helper) stores optional `extra_args` from `archival.LiveExtraArgs`: `--live-from-start`, `--wait-for-video {seconds}` capped at 86400, and `--rewind-media-url` for an `http(s)` media URL (`internal/archival/enqueue.go:20-44`). The download role `LISTEN`s `download_jobs` (`internal/download/download.go:98-100`) and writes the spool. Ingest `LISTEN`s `ingest_jobs` and moves spool files into `DOWNLOADS_DIR/{videoID}/` (`internal/ingest/fs.go:22-33`). While a capture is open, updates of `videos.video_path`, `playable_through`, `duration_seconds`, or `ingest_open` `NOTIFY video_playable` (`migrations/00168_capture_lifecycle.sql:5-18`). The download role queues 30-second transcription ranges near the playable edge and 120-second ranges during catch-up through `plugin.EnqueueID`. See [Measuring live progress](01-link-to-ytdlp.md#47-measuring-live-progress) for what the job log and queue cursor mean.

## Browser extension submit

Packaging lives in `extensions/`. `extension-common/` is the shared source. `chrome-extension-v3/common/` and `firefox-extension/common/` carry the same `archiveUrl`.

The URL enters at `archiveUrl` (`extensions/extension-common/rewind_common.js:87-103`): `POST {serverUrl}/api/extension/archive` with bearer auth and JSON `{url, live_from_start?, wait_for_video?, media_url?}`.

Callers:

- Popup archive button (`popup_impl.js:430-437`) passes the active tab URL, `live_from_start` if the page looks live and the checkbox is on, `wait_for_video` as minutes times 60, and `media_url` only when the inspect result says live.
- Background `archive:url` message (`background_impl.js:50-65`) posts only `{url}`.

Server (`cmd/web/internal/web/server.go:702-708`, `extension.go:454-486`):

- If the request context is marked live product, the handler returns 404 and does not enqueue (`extension.go:456-458`).
- Otherwise it requires an extension bearer token, trims `url`, calls `archival.EnqueueURLOpts` with `LiveExtraArgs`, and returns `{job_id, redirect: "/jobs/"+id}`.
- That inserts or reuses a `download_jobs` row (`archival/enqueue.go:61-174`). Playlist/channel URLs become a playlist job and drop `extra_args` (`enqueue.go:69-70`, `101-109`). Live channel URLs are forced onto the single-video path (`enqueue.go:92-99`). Tenant other than the OSS tenant is rejected here (`enqueue.go:75-78`).

Other extension routes, not byte reads: `GET /api/extension/auth/start`, `auth/finish`, `status`, `status/stream`; `POST /marks`, `/cookies`, `/logout`. Zip/xpi downloads are `GET /extension/rewind-chrome.zip` and `/extension/rewind-firefox.xpi` (`server.go:713-714`).

## Disk layout

Verified in `docker-compose.yml`, `docker-compose.dev.yml`, and `docker-compose.example.yml`. Published installations select the ML device settings from `hwaccel.ml.yml`. The `docker-compose.gpu.yml` overlay also grants the web service GPU access. Neither file changes model storage.

| Env | Container path | Host bind | Who |
| --- | --- | --- | --- |
| `SPOOL_DIR` | `/spool` | `./bin/spool` | `rewind` in all three compose files. Default in code if unset is the process temp dir for `MasterSource` (`media.go:90-93`). Admin storage page default `/spool` (`cmd/web/handlers/admin/storage.go:175`). |
| `DOWNLOADS_DIR` | `/downloads` | `./bin/download` | `rewind` and `rewind-ml` in all three. Code default `/downloads` (`builtin/defaults.go:14-16`, `cmd/ml/main.go:71`). |
| `EXPORTS_DIR` | `/exports` | `./bin/exports` | `rewind` and `rewind-ml` in all three. Code default `/exports` (`server.go:474-476`, `768-770`). |
| `FONTS_DIR` | `/fonts` | `./bin/fonts` | `rewind` only, all three compose files. |
| `AUDIO_DIR` | `/audio` | `./bin/audio` | **dev compose only** (`docker-compose.dev.yml:59`, `80`). Absent from `docker-compose.yml` and `docker-compose.example.yml`. Code then uses `/audio` if that directory exists, else `./bin/audio` (`audiobeds.go:24-32`). |
| `WHISPER_MODEL_DIR` | `/models/whisper` | `./bin/models/whisper` | `rewind-ml`. |
| `OLLAMA_MODELS` | `/models/ollama` | `./bin/models/ollama` | `rewind-ml`. |
| `VISION_MODEL_DIR` | `/models/vision` | `./bin/models/vision` | `rewind-ml`. |
| `TEXTCLS_MODEL_DIR` | `/models/textcls` | `./bin/models/textcls` | `rewind-ml`. |
| `DIARIZE_MODEL_DIR` | `/models/diarize` | `./bin/models/diarize` | `rewind-ml`. |
| `AUDIO_EVENTS_MODEL_DIR` | `/models/audio_events` | `./bin/models/audio_events` | `rewind-ml`. |
| `IMAGEGEN_STAMP` dir | `/models/imagegen` | `./bin/models/imagegen` | `rewind-ml`. |
| `ALIGNMENT_MODEL_DIR` | `/models/alignment` | `./bin/models/alignment` | **dev compose only** (`docker-compose.dev.yml:141`, `170`). Not in `docker-compose.yml` or `docker-compose.example.yml`. |
| `RUNTIME_DIR` | `/runtime` | `./bin/runtime` plus named volumes `audio_events_runtime`, `diarize_runtime`, `imagegen_runtime` | `rewind-ml`. Dev also mounts `alignment_runtime`. |
| Postgres data | `/var/lib/postgresql/data` | `./bin/dev/postgres/data` | `postgres` service, all three. |

Clip exports: `/exports/clips/{clipUUID}/{exportUUID}{ext}`. Stitch exports: `/exports/stitch/{jobUUID}{ext}`. Stitch posters: `/exports/stitch/{jobUUID}.poster.png`. Face crops sit beside the video master under `DOWNLOADS_DIR`, not under exports.

`MasterSource` copies a remote master into `SPOOL_DIR` (or the OS temp dir) only when there is no local file and no `PublicURL` (`media.go:78-128`). That temp file is not the archive.

### Temporary render and segment files

The encoder and downloader each run a cleanup pass at startup and hourly
(`internal/scratch/cleanup.go`). A directory and every file inside must be
older than 24 hours. Unknown entries, symbolic links and recent writes
protect the whole directory. The sweep only recognizes these workspaces.

- Under `EXPORTS_DIR/stitch/.stitch-parts-<digits>/`, only `part-<digits>.nut`
  and `timeline.ffconcat` qualify. The renderer refreshes the directory timestamp
  every five minutes and removes its workspace when it exits normally.
  During stitching the encoder checks the configured export free-space
  thresholds every three seconds and stops the render if it crosses a limit.
- Under `SPOOL_DIR/segments/<user UUID>/<64 hex digits>/tmp<8 characters>/`,
  only a leftover `canonical.sqlite` qualifies. New compaction runs open a
  private temporary SQLite database so a killed worker releases the index.
  The persistent source lookup indexes retain their original paths.

The scratch sweep leaves final exports, recording data, receipts, manifests
and project assets in place. Logs report bytes removed per area. A YouTube
upload alone does not trigger this cleanup.

## Postgres queue and NOTIFY

Job tables that workers claim:

| Table | Created | Channel | When | Who LISTENs |
| --- | --- | --- | --- | --- |
| `download_jobs` | `00005_jobs.sql:2-22` | `download_jobs` | AFTER INSERT trigger, payload job id (`00005_jobs.sql:43-65`) | Download role (`download.go:98`). Also the web `events` hub (`internal/events/events.go:66-71`). |
| `download_jobs` | | `download_job_cancelled` | AFTER UPDATE OF status when the new status is `cancelled` (`00174_cancel_download_jobs.sql:7-18`) | `events` hub. Download cancel loop subscribes to that hub channel (`internal/download/cancel.go:136`). The download role's own `LISTEN` list is only `download_jobs`. |
| `download_jobs` | | `jobs_ui` | INSERT, UPDATE, or DELETE, skipped when the row is unchanged (`00073_jobs_ui_notifications.sql:6-18`) | `events` hub. UI wake, not a worker claim. |
| `ingest_jobs` | `00005_jobs.sql:27-37` | `ingest_jobs` | AFTER INSERT, payload job id (`00005_jobs.sql:52-70`) | Ingest role (`internal/ingest/start.go:81`). Not on the `events` hub list. |
| `ml_jobs` | `00052_ml_jobs_context_sets.sql:5-23` | `ml_jobs` | AFTER INSERT or UPDATE OF `status`, payload job id. Original insert-only trigger was replaced (`00057_ml_recovery.sql:10-11`). | `rewind-ml` (`cmd/ml/main.go:128`) and the `events` hub. |
| `ml_jobs` | | `jobs_ui` | same row trigger as download jobs (`00073:19-20`) | `events` hub. |
| `ml_runtime_health` | `00062_runtime_health.sql` | `jobs_ui` | I/U/D (`00073:21-22`) | `events` hub. Not an ML claim channel. |
| `clip_exports` | `00009_settings_exports.sql:12-26` | `clip_exports` | No trigger found. Application `SELECT pg_notify('clip_exports', id)` on enqueue, requeue, and missing-file download (`clip_api/export_enqueue.go:171`, `208`; `export_download.go:57`; admin requeue). | Encode role (`internal/encode/encode.go:90`) together with `stitch_jobs`. Not on the `events` hub list. |
| `stitch_jobs` | `00026_stitch_jobs.sql:2-24` | `stitch_jobs` | AFTER UPDATE of status, priority, queue position, progress, stage, poster, log (`00149_exports_queue_service.sql:32-39`). Inserts notify from Go after commit (`internal/stitch/render_jobs.go:680`) and from admin/MCP requeue. | Encode role (`encode.go:90`) and the `events` hub. |
| `stitch_jobs` | | `stitch_jobs_changed` | Same UPDATE trigger as `stitch_jobs`, plus supersession updates (`00176_stitch_export_supersession.sql:18-32`), plus `SELECT pg_notify` in `hand_internal_stitch_compilation.sql:22` after a stitch job insert. | `events` hub only. Encode does not `LISTEN` this name. Hub comment (`events.go:63`) calls this the insert notify and `stitch_jobs` the queue update. |
| `stitch_alignment_jobs` | `00082_stitch_alignment_jobs.sql` | `stitch_alignment_jobs_changed` | Explicit `pg_notify` in stitch store SQL, not a table trigger (`hand_internal_stitch_store.sql` and `internal/stitch/store.go:623`, `634`). | No `LISTEN` found. Alignment worker polls (`alignment_worker.go:131-136`: "Polling is the recovery path; database notifications may be added as a wake-up"). |
| `videos` | | `video_playable` | AFTER UPDATE of `video_path`, `playable_through`, `duration_seconds`, `ingest_open` when one of those changes (`00168_capture_lifecycle.sql:5-18`) | `events` hub. Playback subscribers reread the row. |
| `show_note_room_events` | `00054_collaborative_show_workspace.sql:63-89` | `show_note_room_events` | AFTER INSERT, payload `show_note_id` | Web room hub (`cmd/web/internal/shownote/room_events.go:13`), MCP (`internal/mcp/server.go:427`), and the `events` hub. |
| `context_windows` | | `context_windows_changed` | I/U/D, payload video id (`00061_workflow_recovery.sql:14-20`) | `events` hub. |
| `visual_index_sets`, `face_index_sets`, `people` | `00058_visual_people.sql:46-51` | `visual_changed` | AFTER INSERT OR UPDATE, statement trigger, empty payload. Also an explicit `pg_notify` in `vision_queries.sql`. | `events` hub. |
| `runtime_settings` | `00064_agent_settings.sql:48-51` | `runtime_settings` | AFTER INSERT OR UPDATE, statement | `internal/runtimecfg/settings.go:436`. Not on the `events` hub list. |
| `youtube_uploads` | `00173_youtube_upload_tracking.sql:2-43` | `youtube_uploads_changed` | AFTER INSERT OR UPDATE, JSON payload of export kind, export id, project id | `events` hub. |
| `video_transcripts` | | `video_transcripts` | Explicit query `NotifyVideoTranscript`, not a trigger (`hand_internal_db_transcript_notify.sql:6`) | Transcript progress SSE (`video_api/transcript_events.go:169`). Not on the `events` hub list. |
| `stitch_projects` | | `stitch_projects_changed` | Explicit SQL in stitch store/youtube queries, and the supersession trigger above | `events` hub. |

`events.Default.Start` listens to: `visual_changed`, `ml_jobs`, `show_note_room_events`, `show_note_documents`, `context_windows_changed`, `download_jobs`, `stitch_jobs`, `stitch_jobs_changed`, `jobs_ui`, `stitch_projects_changed`, `video_playable`, `youtube_uploads_changed`, `download_job_cancelled` (`events.go:66-71`).

`asset_jobs` is a boolean claim filter on ingest, not a table (`job_queries.sql` comments around the ingest claim). `export_queue_control` is a singleton settings row (`00132_export_queue_control.sql`), not a NOTIFY queue. `compilation_executions` and `compilation_changed` are dropped in the up section of `00125_drop_compilations.sql:1-7`. The channel is recreated only in that migration's down section.

`agent_runs` is a poll queue. `agent.Start` claims with `ClaimAgentRun` and sleeps one second when empty (`internal/agent/local.go:31-48`). No NOTIFY.

## MCP and the in-app agent

Both enqueue ML work only through `plugin.Enqueue` / `plugin.EnqueueID` (`pkg/plugin/plugin.go:249-285`). That calls the registered `ML` plugin. OSS `LocalML.Enqueue` inserts `ml_jobs` (`pkg/plugin/builtin/ml.go:19-20`, `105-116`) and does not `NOTIFY` itself; the `ml_jobs` trigger does. Callers are told not to insert `ml_jobs` themselves (`plugin.go:249`).

HTTP MCP is `s.Any("/mcp", rewindmcp.Handler(...))` (`server.go:730`). Tools that need a job call `plugin.EnqueueID` (transcription, `internal/mcp/transcription.go:132-135`) or `plugin.Enqueue` (OSINT classify, `internal/mcp/osint.go:1046-1053`). Dry-run checks that an ML plugin is registered and does not write (`internal/mcp/dry_run.go:25`).

The in-app assistant does not have a second queue API. `agent.Start` runs only when live ingest is unset and `REWIND_DISABLE_AGENT_WORKER` is off (`server.go:103-112`). Each run opens `rewindmcp.LocalSession` (`internal/agent/local.go:138`, `internal/mcp/local.go:13-36`), an in-memory session on the same tool registry with scopes `mcp:read` and `mcp:write`. Tool calls therefore hit the same `plugin.Enqueue` path. `GET /agents` is an activity page over `agent_runs` / `agent_activity_*`, not an enqueue endpoint (`cmd/web/handlers/content/agents.go:22-28`).

Other `plugin.Enqueue` callers outside MCP, for the boundary: ingest after a file is placed (`internal/ingest/jobs.go:786`, `whisper.go:199`), vision (`internal/vision/enqueue.go:62`), diarize, audio events, context windows, live slices, and the admin transcription backfill. They use the same door.

## Unverified

- No `pg_notify('show_note_documents', ...)` producer was found. The `events` hub still `LISTEN`s that name (`events.go:67`), and materialize subscribes to it (`shownote_api/materialize.go:362`). Wakeups on that name would have to come from a hub `Notify` that was not found, or from a notification outside this tree.
- `stitch_alignment_jobs_changed` is emitted and has no `LISTEN`. The alignment role polls. Whether a future listener was intended is only the comment in `alignment_worker.go:131-132`.
- `clip_exports` has no INSERT/UPDATE trigger. A raw SQL insert that skips the Go `pg_notify` calls will not wake the encoder until something else notifies or the process polls. Encode's listen loop was not re-read for a poll fallback.
- Remote `PublicURL` Range behavior is the remote server's. This app only 302s (`blob.go:25-27`). OSS disk never sets a URL.
- `c.File` Range support is Echo's `http.ServeContent` wrapper. This audit did not re-read the vendored `echo.Context.File` body; `ServeContent` call sites in this repo are the ones cited above.
- Published compose (`docker-compose.yml`, `docker-compose.example.yml`) does not mount `./bin/audio` or `./bin/models/alignment`. Dev compose does. A non-dev stack's audio-bed directory is whatever `AUDIO_DIR` or `/audio` is inside the image, which was not inspected.
- Host port for the web UI is `${WEBSERVER_PORT}` mapped to container `8080` (`docker-compose.yml:41`, `73`). The numeric host port is not fixed in the compose file.
- Live-product 404 for `POST /api/extension/archive` depends on `ctxkeys.LiveProduct` being set on the request (`extension.go:456`). Where that flag is set was not traced.
- Private R2/tenant blob implementations are not in this tree. Only the `org/{tenant}/...` check in `MasterSourceAt` and the Blob interface comment describe that layout.
