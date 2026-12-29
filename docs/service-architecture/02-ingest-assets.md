# Ingest: claimed `ingest_jobs` row through playable media and follow-on jobs

Read-only audit of the Rewind source. Code wins over the wiki. The architecture page (`engineering/architecture`, revision 14) still draws “probe, faststart, move, InsertVideo, plugin.Transcribe”. The worker does not run in that order, and the ingest role does not call `plugin.Transcribe`.

There is no `video_files` table. The playable file is `videos.video_path`. Derived files are paths under `DOWNLOADS_DIR/{video-id}/` (default `/downloads`).

## What “playable” means

Two different writers publish a master.

1. While a live or kept capture is still open, the **download** role remuxes a snapshot to `{id}.video.mp4` and sets `videos.playable_through` with `ingest_open=true`. That file can stream before the ingest job runs. Asset jobs refuse it until `ingest_open` is false.
2. The **ingest** job then moves the spool, calls `PublishVideoMedia` (sets `video_path`, `media='file'`, `file_size`), and only after that normalizes / faststarts. A successful VOD is not remuxed by the downloader; ingest is the first publisher.

Playback does not wait for the SHA-256, preview, seek sprites, waveform, or Whisper.

## Sequence

```mermaid
sequenceDiagram
  participant PG as Postgres
  participant Role as rewind ingest role
  participant IW as ingest worker
  participant Disk as DOWNLOADS_DIR/id
  participant AW as asset worker
  participant ML as rewind-ml

  Note over PG: INSERT ingest_jobs fires NOTIFY ingest_jobs
  Role->>PG: LISTEN ingest_jobs
  Role->>IW: wake (also 30s idle poll)
  IW->>PG: DequeueIngestJob asset_jobs=false<br/>status=processing, attempts+1
  IW->>PG: InsertVideo (metadata, path often still null)
  IW->>Disk: rename spool to {id}.video.ext
  IW->>PG: PublishVideoMedia (playable path + size)
  IW->>Disk: ensureStreamableMP4 (faststart or one normalize remux)
  IW->>PG: PublishVideoMedia again if path changed
  IW->>Disk: streams manifest, thumbnail, caption sidecar
  IW->>PG: ffprobe into probe_data, second InsertVideo
  IW->>PG: plugin.Enqueue transcribe and/or diarize<br/>only when conditions below hold
  IW->>PG: EnqueuePostIngestAssetsJob asset_scope=all
  IW->>PG: MarkIngestJobSucceeded
  PG-->>AW: NOTIFY ingest_jobs (insert only)
  AW->>PG: DequeueIngestJob asset_jobs=true<br/>skipped while videos.ingest_open
  AW->>Disk: preview, waveform, caption job, then deferred seek
  Note over ML: transcribe is a later process.<br/>Word times are written there, not in this ingest job.
```

## 1. Role startup

`pkg/rewindapp.Run` default roles are `web,download,ingest,encode,alignment,sfu,migrate` (`pkg/rewindapp/run.go:36`). `REWIND_ROLES` containing `ingest` starts `ingest.Start` (`pkg/rewindapp/run.go:196-198`). The wiki’s role list omits `alignment`; the constant includes it. Alignment is the stitch worker, not this ingest path.

`ingest.Start` (`internal/ingest/start.go:36-109`):

| Step | Where |
| --- | --- |
| Load runtime settings for service `"ingest"` | `start.go:44` |
| Log `DOWNLOADS_DIR` (default `/downloads`) and `SPOOL_DIR` (default `/spool`) | `start.go:48-51`, `internal/ingest/utils.go:45-50` |
| `RecoverStuckIngestJobs`: `processing` rows with `updated_at` older than 5 minutes go back to `queued`. Attempts are not incremented | `start.go:55`, SQL `internal/db/sql/queries/job_queries.sql:268-273` |
| `FailExcessiveRetryIngestJobs`: `queued` and `attempts >= 5` become `failed` | `start.go:60`, SQL `job_queries.sql:278-291` |
| Backfill `video.created` | `start.go:63` |
| Loops: stuck-job recovery every 2 minutes; stale open-capture close every 2 minutes; asset catchup; link harvest; storage purge every 5 minutes | `start.go:69-70, 95-97, 131-150`; `open_capture_recovery.go:16-26` |

The 5-minute storage loop finishes a deletion whose request died after the deletion row was written. It is crash recovery. Deleting a source leaves generated files unless `delete_generated` is set.
| `LISTEN ingest_jobs` via `db.RunListenLoop`. Any notification wakes workers. The payload is ignored | `start.go:81-83`; trigger `internal/db/sql/migrations/00005_jobs.sql:52-70` |
| 32 ingest goroutines and 32 asset goroutines. The live cap is `processing.ingest_workers` / `processing.asset_workers` (default 2, env `INGEST_WORKERS` / `ASSET_WORKERS`, range 1–32). Surplus slots park in `WaitWorker` | `start.go:72-92`; `internal/runtimecfg/settings.go:99-101`; `internal/runtimecfg/settings.go:471-479`; `internal/ingest/worker.go:51-56` |

`NOTIFY` is `AFTER INSERT` only (`00005_jobs.sql:67-70`). Claim, heartbeat, and success do not notify. Workers also wake every `ingestIdlePoll` (30s) (`start.go:27`, `worker.go:163`).

Claim (`worker.go:59-165`, SQL `job_queries.sql:299-363`):

- `asset_jobs=false` (media ingest): download has `info_json_path` or `spool_dir`, and `asset_scope` is null or blank. Order is `created_at`. Priority shows do not jump this queue.
- `asset_jobs=true`: no spool/info, **or** `asset_scope` is set (including post-ingest `'all'`). Skips the row when `videos.ingest_open` is true (`job_queries.sql:308-309`). Seek-scoped rows sort after every other asset job (`job_queries.sql:332-333`).
- `FOR UPDATE OF ij SKIP LOCKED`. Sets `status='processing'`, `attempts=attempts+1`, `started_at=now()`.
- Heartbeat every 30s writes `updated_at` and `progress` (`worker.go:21-48`, `progress.go:16-18`, SQL `job_queries.sql:367-372`). Recovery treats 5 minutes of silence as dead.
- Panic or error calls `MarkIngestJobFailed` and, for a media ingest, `clipready.RecordDownloadFailed` (`worker.go:150-175`). Shutdown of an asset job requeues that claim and refunds the attempt (`worker.go:177-187`, `internal/db/sql/queries/asset_shutdown_queries.sql:4-14`).

`job_status` is `queued | processing | succeeded | failed` (`internal/db/sql/migrations/00002_types.sql:15`).

## 2. Ordered media ingest (`processIngestJob`)

Function: `internal/ingest/jobs.go:313`. Progress step names are `normalize`, `streams`, `thumbnail`. Preview, waveform, and seek are **not** steps of this job.

1. **Require info JSON.** Missing file with an existing `video_id` becomes an asset job (`jobs.go:315-326`). Otherwise the job fails.
2. **Canonical src and existing row.** Job URL wins over yt-dlp `webpage_url` (`jobs.go:335-412`). Existing row keeps its `src` and UUID. New id is UUIDv5 of canonical domain + yt-dlp id when both exist, else random (`jobs.go:429-440`).
3. **First `InsertVideo`.** Metadata only. `video_path` / `thumbnail_path` are the previous row’s paths or null. `probe_data` and hash are null. `media` is `metadata` only for a metadata job that still has no path; otherwise `file` (`jobs.go:301-310, 453-482`). Upsert key is `(tenant_id, src)`. OSS tenant is `db.OSSTenant()`. On conflict, `duration_seconds` is **replaced** by the incoming value, not coalesced (`internal/db/sql/queries/video_queries.sql:68-81`). `video_path` is coalesced, so a null path does not wipe a master already published by the downloader.
4. **`attachChannel`.** Upserts `channels` when the source is groupable and sets `videos.channel_row_id` and format (`internal/ingest/channel.go:18-79`). Then `channellinks.HarvestVideo`.
5. **`automarkers.IngestFromInfoJSON`.** Chapter and description markers only. Comment timestamps are not imported here (`internal/automarkers/extract.go:27-41`). `jobs.go:515-516` says ordinary ingest leaves comment sidecars alone.
6. **Spool caption import (before the move).** If `spool_dir` has a caption file, `ingestTranscriptFile` (`jobs.go:489-507`, `internal/ingest/captions.go:24, 148`). This path is not gated by `ingest.catchup_caption_import`. VTT is cleaned to cue `start`/`end`/`text`. The VTT parser does not fill `Cue.Words` (words are assigned only from Whisper JSON: `pkg/captions/whisper_json.go:84-103`). A metadata job with `subtitle-fetch.error` sets subtitle state `failed`; no file sets `unavailable`.
7. **Format-specific download (`extra_args` contains `-f`) with an existing master.** Files go to `{id}/streams/` via `mergeFormatDownload`. No master overwrite, no post-ingest asset job. Job is marked succeeded (`jobs.go:524-541`, `internal/ingest/streams.go:27-96`).
8. **Link download and ingest to the video** before the move so a crash can retry against the same row (`jobs.go:544-547`, `jobs.go:260-264`).
9. **Move spool to `DOWNLOADS_DIR/{videoID}/`.** `moveVideoToPermanentStorage` (`internal/ingest/fs.go:26-186`). Progress step `normalize` (`jobs.go:551-552`).
   - One preferred container is chosen (`pickPreferredVideoPath`, `fs.go:529-600`): readable ffprobe video beats a stub; then extension priority `.mp4` (0) over `.ts` (5); then largest file. Files under 1024 bytes are ignored. Other containers stay in the spool (`fs.go:62-66`: “retaining alternate source video”). They are not deleted.
   - If `{id}.video.mp4` already exists, it is replaced only when both durations probe and the candidate is **at least as long** (`candidateMayReplaceArchive`, `fs.go:189-217`). A failed or shorter probe keeps the existing master (`fs.go:91-103`). This is the “one remux kept” behavior. The string “one remux kept” does not appear in the tree.
   - Rename into the archive, then **`PublishVideoMedia` immediately**, before faststart and before the hash (`fs.go:137-148`, `internal/ingest/publish_media.go:16-32`, SQL `video_queries.sql:361-366`). Empty or non-regular files fail the job.
   - **`ensureStreamableMP4`** (`fs.go:156-167, 709-787`). Already-playable MP4 gets `ApplyFaststart` only when `moov` is not already before `mdat`. Anything else is one normalize pass to `{base}.mp4` (`.video.mkv` becomes `.video.mp4`). Output is probed before it replaces the source. A second concurrent remux waits on `{file}.normalize.lock` and does not start another ffmpeg (`fs.go:749-758`). If the normalized file is shorter than the existing master, the candidate is deleted and the old master stays (`publishNormalizedCandidate`, `fs.go:790-802`).
   - SHA-256 and size after normalize (`fs.go:170-180`).
   - `persistDirToBlob` copies the directory through the blob plugin. Local disk keys that already point at the same path are skipped (`internal/ingest/blob.go:12-33`).
10. **Metadata jobs** force `video_path` back to the preserved path and clear hash/size (`jobs.go:564-568`). They do not enqueue ML or post-ingest assets.
11. **Second publish** of the final path, thumbnail, and hash (`jobs.go:582-585`). Non-metadata with no path fails (`jobs.go:591-592`).
12. **Streams manifest**, best-effort. No `streams/` directory means the function returns without writing a file. The player uses the master (`jobs.go:586-590`, `streams.go:151-194`).
13. **Thumbnail in this job**, not deferred (`jobs.go:605-611`). Failure is a warning.
14. **Canonical caption import from the permanent dir** (`jobs.go:616-627`, `captions.go:257-277`). Again not gated by the catchup switch. Silence-only or missing speech sets `needTranscript`. A stored primary with speech can be rewritten to `{id}.captions.{lang}.vtt` without ASR (`materializeStoredTranscript`, `captions.go:234-251`).
15. **ffprobe** of the master into `videos.probe_data` (`jobs.go:629-643`, `pkg/ffmpeg/probe.go:71-89`). Failure is a warning. This is the ingest probe. It is not the first probe: preferred-file selection and normalize already probed.
16. **Second `InsertVideo`** with path, thumb, hash, size, probe (`jobs.go:646-672`).
17. **Face selection, not a face job.** If this is a new file, a metadata row becoming `file`, or the row was `ingest_open`, and `FACE_AUTO_SCAN_ENABLED` is not `"false"`, and duration is known and `media='file'`: `AutoSelectFaceVideo` inserts `face_index_selections(video_id, enabled=true)` `ON CONFLICT DO NOTHING` (`jobs.go:677-683`, `internal/vision/selection.go:21-28`, `internal/db/sql/queries/vision_queries.sql:25-32`). A channel selection with `enabled=false` blocks the insert. **No `face_index` ml_job is inserted here.**
18. **Segment-capture marker only.** If `{id}.segment-capture.json` exists, `videos.assets_status._segment_capture` is set queued (`jobs.go:686-695`, key `internal/ingest/segment_compaction.go:16`). Compaction itself runs later in asset catchup, not in this job.
19. **`videos.assets_status`** from disk (`verifyAllAssetStatusFor`, `internal/ingest/catchup.go:675-722`). At this moment preview, waveform, and seek are normally false.
20. **Refresh revisions.** If `download_jobs.refresh` and title or description changed, one `video_revisions` row (`jobs.go:708-737`).
21. **Follow-on enqueue** only when kind is not `metadata` and a path exists (`jobs.go:744-758`). See the jobs table. Then `MarkIngestJobSucceeded` (`jobs.go:760`).

### Duration repair is a trigger, not a worker step

`repair_duration_from_probe` (`internal/db/sql/migrations/00168_capture_lifecycle.sql:23-37`):

- If `NEW.ingest_open` **or** this update’s `OLD.ingest_open` is true, return unchanged. An open capture, and the update that closes it, do not copy probe duration into `duration_seconds`.
- Otherwise, if `duration_seconds` is null or `<= 0`, ceil `probe_data.format.duration` into `duration_seconds` when the text is a short numeric literal.

The worker never calls a duration-repair function. `CloseVideoIngest` (download role, live / keep / failed capture) is what writes the probed length and sets `ingest_open=false` (`video_queries.sql:548-558`, `internal/download/playable.go:458-504`). A successful VOD does not take that path (`internal/download/download.go:423-428`). Its duration is whatever info JSON put in `InsertVideo`, unless that value was null/`<=0` and the row was already closed so the trigger could fill it from `probe_data`.

`InsertVideo` can overwrite a probed `duration_seconds` with the info-JSON length (`video_queries.sql:81`). That is an overwrite, not a repair.

### Open downloads, partial finish, MPEG-TS

| Case | What happens |
| --- | --- |
| Growing capture | Download `publishGrowingCapture` (`internal/download/playable.go:330-455`) snapshots the spool file, remuxes to `{id}.video.mp4`, `OpenVideoIngest` (clears `duration_seconds`, sets `ingest_open`), `SetVideoPlayable` (sets `playable_through` and `video_path` only while `ingest_open`). Spool file is not deleted. |
| One remux at a time | `remuxSlot` (`playable.go:25-26`) and `acquireGrowingRemux` stop a second faststart remux of the same growing file. A shorter or unprobeable candidate is not published (`candidateKeepsArchive`, `playable.go:259-269`). |
| MPEG-TS argv | `remuxArgs` (`playable.go:285-304`): `-map 0:v? -map 0:a? -c copy`, plus `-bsf:a aac_adtstoasc` when the snapshot extension is MPEG-TS, then `-movflags +faststart -f mp4`. If the ADTS bitstream filter fails, it retries without it (`remuxFaststart`, `playable.go:272-278`). |
| Ingest of that TS | If the spool still has a `.ts` and a readable `.mp4`, `pickPreferredVideoPath` keeps the MP4 (priority 0 vs 5). A lone `.ts` is moved to `{id}.video.ts` and `ensureStreamableMP4` normalizes it because `IsStreamableMP4` requires an mp4 container (`pkg/ffmpeg/helpers.go:353-360`). |
| Partial finish | `finish_partial` keeps the capture (`job_queries.sql:441-453`). `archiveKeptDownload` marks the download succeeded and calls `ingest.EnqueueForDownload` (`internal/download/stop.go:106-123`). Ingest then runs the normal move. A failed download that is not “keep” still calls `finishOpenDownload` but returns the download error and does not enqueue ingest (`download.go:406-410`). |
| Live / keep / error | `finishOpenDownload` remuxes and closes ingest **before** `EnqueueForDownload` (`download.go:426-467`). |
| Successful VOD | No live remux. Ingest is the publisher (`download.go:423-425`). |
| Stale `ingest_open` | Ingest loop closes rows open for 5 minutes with no `processing` download, after a probe (`open_capture_recovery.go:30-65`, SQL `video_queries.sql:560-572`). |
| Asset jobs | `DequeueIngestJob` will not claim derived assets while `ingest_open` (`job_queries.sql:308-309`). |

Duplicate ingest: unique index `ingest_jobs_one_active_video_scope` on `(video_id, scope_key)` while `queued` or `processing` (`internal/db/sql/migrations/00138_ingest_job_progress.sql:39-42`). `scope_key` is `coalesce(asset_scope,'')`. `EnqueueIngestJob` `ON CONFLICT DO NOTHING` and returns the existing active row (`job_queries.sql:211-235`). x.com URLs also dedupe in Go before insert (`internal/ingest/enqueue_source.go:44-67`). A second active full ingest is not a second remux.

## 3. Post-ingest asset job (`asset_scope`)

`enqueuePostIngestAssets` (`jobs.go:815-830`) inserts another `ingest_jobs` row on the same download with `asset_scope='all'` (`EnqueuePostIngestAssetsJob`, `job_queries.sql:237-263`). It does nothing if any other active asset job already exists for the video (`shouldEnqueuePostIngestAssets`, `jobs.go:803-812`).

`processAssetRegenerationJob` (`jobs.go:31-226`) does not move the spool. It resolves the master and runs `assetRegenSteps` (`internal/ingest/progress.go:148-156`):

| Scope | Steps |
| --- | --- |
| `all` or `""` | `streams`, `thumbnail`, `preview`, `waveform`, `captions`, `seek` |
| anything else | that one name |

`scheduleSeek` (`jobs.go:236-244`): scope `seek` runs now; scope `all` enqueues a **second** job with `asset_scope='seek'` and returns (`enqueueDeferredSeek`, `jobs.go:267-289`). If that enqueue fails, seek runs in the `all` job. Other scopes skip seek.

Captions inside an asset job (`jobs.go:160-177`):

- Scope `captions`: `enqueueCaptionReplace` (may replace a finished transcript, priority 10, prompt `asr-replace`).
- Scope `all`: `enqueueTranscriptIfMissing`. Disk import of a sidecar runs only when `captionImportEnabled` (`ingest.catchup_caption_import`, default false; `REWIND_DISABLE_CATCHUP_CAPTION_IMPORT=1` forces off) (`internal/ingest/caption_import.go:36-47`, `whisper.go:136`). The first media ingest does **not** use this switch.

Seek failure fails the asset job. Thumbnail, preview, waveform, and caption enqueue failures are warnings. The job still calls `MarkIngestJobSucceeded` unless seek returns an error (`jobs.go:190-225`).

Asset catchup (`internal/ingest/catchup.go`) is a separate loop. It can faststart, normalize, enqueue the same `all` regeneration job (`catchup.go:1225`), enqueue transcribe, and call `enqueueArchivedAnalysis` (diarize + audio events) (`catchup.go:430-431`, `analysis.go:49-61`). That is not the claimed ingest row. It is how sound events get queued when the ingest job itself did not queue them.

## 4. Output files under `/downloads/{video-id}/`

`downloadsDir()` is `DOWNLOADS_DIR` or `/downloads` (`utils.go:45-47`). The wiki name `{id}.video.mp4` matches `destFilenameForIngestAsset` (`fs.go:240-241`) after `ensureStreamableMP4` rewrites the extension to `.mp4` (`fs.go:749`). A video that fails normalize can remain `{id}.video.mkv` (or `.ts`, `.webm`, …). Download’s early master is always `{id}.video.mp4` (`internal/download/playable.go:133-145`).

| Path | When | Writer |
| --- | --- | --- |
| `{id}.video.mp4` | Normal success | `fs.go:241, 749` |
| `{id}.video.{ext}` | Normalize failed or not yet run | `fs.go:241` |
| `{id}.info.json` | Spool had `*.info.json` | `fs.go:228-229` |
| `{id}.captions.{lang}.vtt` | Sidecar rename, or later Whisper VTT | `fs.go:233-235`; ML `cmd/ml/captions.go:37-44` |
| `{id}.src_thumbnail.{jpg,jpeg,png,webp}` | Largest spool image | `fs.go:245-246` |
| `{id}.thumbnail.jpg` | Ingest job (legacy hardlink/copy of `sm`) | `thumbnails.go:48, 140-153` |
| `{id}.thumbnail.{xs,sm,md,lg,xl,2xl}.jpg` | Same thumbnail pass. Widths 320, 640, 768, 1024, 1280, 1536 | `thumbnails.go:29-36, 126-127` |
| `{id}.preview.mp4` | **Deferred** to asset job | `previews.go:26` |
| `{id}.segment-capture.json` | Only if spool had `rewind-segment-capture.receipt` | `fs.go:54-55` |
| `waveform/waveform.json` | **Deferred.** Format `rewind-waveform-v1`, 100 ms, 8000 Hz, mono | `waveform_assets.go:57-58` |
| `waveform/peaks.i16` | **Deferred.** Raw int16 peaks | `waveform_assets.go:58` |
| `waveform/.no-audio` | **Deferred.** Written when probe has no audio codec; no peaks | `waveform_assets.go:52, 88-94` |
| `seek/seek.json` | **Deferred.** Format `rewind-seek-v1` | `seek_assets.go:35, 257` |
| `seek/levels/{coarse,medium,fine}/seek.vtt` | **Deferred.** Intervals 30s, 10s, 1s | `seek_assets.go:38-66` |
| `seek/levels/{level}/seek-NNN.jpg` | **Deferred.** `seek-000.jpg` upward | `seek_assets.go:421-426` |
| `seek/levels/x-fine`, `xx-fine`, `xxx-fine` | Only if `SEEK_ENABLE_XFINE` / `XXFINE` / `XXXFINE` is `1` or `true` (settings `seek.xfine` and siblings, default false) | `seek_assets.go:76-103` |
| `{id}/.seek-work/{level}/` | Work dir. Removed after that level publishes (`seek_assets.go:349-351`). Left behind if the level fails | `seek_assets.go:409-410` |
| `streams/{yt-dlp filename}` and `streams/manifest.json` | Format-specific `-f` downloads, or any files already in `streams/` | `streams.go:48-73, 189` |

`videos.thumbnail_path` is set to the legacy `{id}.thumbnail.jpg` when generation succeeds (`catchup.go:522`).

Source files are `videos.video_path`, `{id}.video.*`, `streams/`, `{id}.info.json`, `{id}.src_thumbnail.*`, and `{id}.segment-capture.json`. Every other regular file in the directory is generated. A source delete leaves those generated files unless the delete also asks for them.

## 5. ffmpeg / ffprobe argv

Ingest jobs set `ffmpeg.WithProgressFunc` (`worker.go:105-107`). `ffmpeg.Run` / `RunCapture` then insert `-progress pipe:1 -nostats` before `-i` (`pkg/ffmpeg/progress.go:34-47, 62-73`). Waveform PCM uses stdout, so that progress token is rewritten to `pipe:3` (`pkg/ffmpeg/helpers.go:406-418`). Seek sheets call `exec.Command("ffmpeg", args)` directly and do **not** get `-progress` or automatic `+faststart` (`internal/ingest/seek_grab.go:149-161`).

`Command.Build` always starts `-hide_banner -y` and, for `.mp4` / `.m4a` / `.mov`, appends `-movflags +faststart` (`pkg/ffmpeg/ffmpeg.go:70-118`). JPEG thumbnails do not get faststart.

| Call | Builder | Argv (progress flags omitted) |
| --- | --- | --- |
| Probe | `pkg/ffmpeg/probe.go:82-91` | `ffprobe -hide_banner -v error -print_format json -show_format -show_streams {path}` |
| Readable-file check | same `Probe`, 60s timeout | `internal/ingest/fs.go:665-672` |
| Duration fallback for seek/waveform | `internal/ingest/seek_assets.go:532-536` | `ffprobe -v error -show_entries format=duration -of default=noprint_wrappers=1:nokey=1 {path}` |
| Keyframe gap | `seek_grab.go:113-120` | `ffprobe -v error -select_streams v:0 -skip_frame nokey -show_entries frame=pts_time -of csv=p=0 -read_intervals 0%+30 {path}` |
| Faststart | `pkg/ffmpeg/helpers.go:182-190` | `ffmpeg -hide_banner -y -i {src} -map 0 -c copy -movflags +faststart -f mp4 {tmp}` then rename over src |
| Normalize | `helpers.go:300-337` plus `ffmpeg.go:109-113` | `ffmpeg -hide_banner -y -i {in} -map 0:v:0 -map 0:a? -sn -dn -map_metadata 0` then either `-c:v copy` (and `-tag:v hvc1` for hevc/h265) or `-c:v libx264 -preset medium -crf 20 -pix_fmt yuv420p`, and either `-c:a copy` or `-c:a aac -b:a 192k`, then `-movflags +faststart {out}` |
| Download MPEG-TS remux (not the ingest role) | `internal/download/playable.go:285-304` | `ffmpeg -hide_banner -y -i {snap} -map 0:v? -map 0:a? -c copy [-bsf:a aac_adtstoasc] -movflags +faststart -f mp4 {dst}` |
| Thumbnail source (2xl, 1536px) from video | `thumbnails.go:79-83`, `helpers.go:97-104`, `ffmpeg.go:217-220, 364-381`, `filters.go:52-53` | `ffmpeg -hide_banner -y -ss 5.000 -i {src} -vf scale=1536:-2 -frames:v 1 -q:v 4 -update 1 {id}.thumbnail.2xl.jpg`. Offset becomes 0 if the file is shorter than 5s (`helpers.go:78-85`). Smaller variants are scaled from that JPEG, not the video. |
| Preview | `previews.go:31-35`, `helpers.go:40-49` | `ffmpeg -hide_banner -y -ss 10.000 -i {src} -t 6.000 -vf scale=480:-2 -c:v libx264 -preset veryfast -crf 28 -pix_fmt yuv420p -an -movflags +faststart {id}.preview.mp4`. Existing file is left untouched (`previews.go:27-29`). |
| Waveform | `waveform_assets.go:133-136`, `helpers.go:394-402` | `ffmpeg -hide_banner -y -i {src} -vn -ac 1 -ar 8000 -f s16le -acodec pcm_s16le pipe:1`. Go buckets the PCM at 100 ms. No ffmpeg peak file. |
| Seek grab (interval ≥ 1.5× GOP) | `seek_grab.go:26-30, 56-71` | `ffmpeg -hide_banner -y -hwaccel none -threads 1 -filter_threads 1 -accurate_seek -ss {t} -i {src} -frames:v 1 -an -vf scale={w}:{h}:force_original_aspect_ratio=increase,crop={w}:{h} -f rawvideo -pix_fmt rgb24 {cue}.rgb` then tile encode `seek_grab.go:96-109` |
| Seek linear | `seek_grab.go:74-93` | `ffmpeg -hide_banner -y -hwaccel none -threads 4 -filter_threads 4 -accurate_seek -ss {start} -i {src} -t {chunk} -an -vf fps=1/{interval}:eof_action=pass,{scale-crop},tile={cols}x{rows} -frames:v 1 -q:v 4 {sheet}.part.jpg` |
| Whisper wav (ML, not ingest) | `cmd/ml/whisper.go:210-219` | `ffmpeg -hide_banner -y -hwaccel none -threads 4 [-ss start] -i {video} [-t dur] -vn -ac 1 -ar 16000 -c:a pcm_s16le {id}.whisper.wav` |
| whisper.cpp (ML) | `cmd/ml/whisper.go:166-207, 336-342` | `{whisper-cli} -m {ggml} -f {wav} -ojf -of {prefix} -np` plus `-t N` if supported, `-fa` only when DTW is off, `-dtw {model}` when the preset is known and `-dtw` is in `--help`, `-l` / `-tr` / `-ng` / `--prompt` when set. `-ojf` is required or the slice fails (`whisper.go:127-130`). |

`NeedsVideoTranscode` is false for `h264`, `h265`, `hevc`, `vp8`, `vp9`, `av1`, and empty (audio-only) (`helpers.go:217-230`). `NeedsAudioTranscode` is false for `aac`, `mp3`, `opus`, `vorbis`, `flac`, and empty (`helpers.go:237-252`).

## 6. Jobs the ingest row enqueues

`plugin.Enqueue` is the door (`pkg/plugin/plugin.go:249-285`). OSS `LocalML.Enqueue` writes `ml_jobs` (`pkg/plugin/builtin/ml.go:19-129`). Full-file `transcribe` whose prompt is not `asr-replace` first tries `ReuseExistingFull`, then `EnqueueIfIncomplete` (`ml.go:54-74`).

| Kind | Enqueued by the media ingest job? | When | Function |
| --- | --- | --- | --- |
| `ingest_jobs` `asset_scope='all'` | Yes, after a real file | No other active asset job for the video. Not for `metadata`. Not for `-f` merge | `jobs.go:757`, `815-830` |
| `ingest_jobs` `asset_scope='seek'` | No, by the asset job | Scope `all` after fast assets, unless a seek job is already active | `jobs.go:181-188, 267-289` |
| `transcribe` | Only if `needTranscript` | Live/was-live (`is_live`, `was_live`, or live status those strings): priority **5**, prompt `""`, and only when `ml.paused` is false. Then `needTranscript` is cleared so `OnArchived` does not enqueue a second one | `jobs.go:744-751`, `whisper.go:55-65, 197-204` |
| `transcribe` | Only if still `needTranscript` | `clipready.OnArchived`: `ml.paused` false, creator `auto_analyze`, policy wants `transcribe`. Priority is the creator policy or **40** (`PriorityFresh`). Prompt **`asr-cpu`** | `jobs.go:753`, `internal/clipready/store.go:55-78`, `policy.go:23-29` |
| `transcribe` | No, if a sidecar or restored primary has speech | `needTranscript` stays false. Cue text without `words[]` still counts as a transcript | `jobs.go:616-627`, `captions.go:274-276` |
| `diarize` | Same `OnArchived` gate | Policy wants `diarize` (default yes), `diarize.model=nemotron-3`, no current turns for this file. Priority **100**, prompt `nemotron3-offline-v1`, model digest `nemotron-3` | `store.go:81-84`, `internal/diarize/enqueue.go:33-35, 103-127`, `client.go:17-24` |
| `diarize` again | Live/was-live only | `enqueueLiveCaptureFollowOn` if that kind is absent. Also `clip_judgment` at priority 40 | `jobs.go:754-756, 766-800` |
| `clip_judgment` | Live/was-live only | Not paused; no existing `clip_judgment` row of any status (`have[kind]` is any row) | `jobs.go:785-793` |
| `audio_events` | **Not by `processIngestJob`** | Asset catchup `enqueueArchivedAnalysis`, or rewind-ml after a **closed** transcribe (`maybeEnqueueAudioEvents`). Needs `audio_events.model=yamnet` and no succeeded set for this file+config. Priority 100 from the missing-work helper; ML backfill uses the parked priority inside `EnqueueForFile` | `analysis.go:52-61`, `cmd/ml/transcribe.go:243-251`, `cmd/ml/audio_events.go:31-54`, `internal/audioevents/enqueue.go:32-33, 65-108` |
| `context_windows` | **Not by the ingest job** | After transcribe, `enqueueEnrichedContext` only when transcript is ready **and** speaker turns are stored if diarize is on **and** a sound-event set is stored if audio events are on **and** `HasContextDemand`. Open ingest only gets `EnqueuePrefix` for a ranged slice | `cmd/ml/analysis_enqueue.go:20-79`, `cmd/ml/transcribe.go:233-241` |
| `speech_tone` | **Not by ingest** | After transcribe, if a transcript exists and `TranscriptFinished` | `cmd/ml/textcls.go:39-59`, called `transcribe.go:253` |
| `face_index` | **Not by ingest** | Ingest only inserts `face_index_selections`. `rewind-ml` `enqueueSelectedFaceIndexes` later calls `EnqueueMLJob` kind `face_index`, priority 500, prompt `samples-5s-v1` | `selection.go:21-28` vs `73-78`; `cmd/ml/vision.go:62-74` |
| `visual_index` | **Not by ingest** | `rewind-ml` maintenance `enqueueVision` / `EnqueueFingerprint`, priority 500, when the vision URL is set. Recent files or files with no index | `cmd/ml/vision.go:18-59`, `internal/vision/enqueue.go:49-69` |
| `align_words` | **Not by ingest** | `transcription.InsertAlignWords` from MCP (`internal/mcp/align_words.go:58, 165`) and from stitch censor export when a flagged word has no time (`internal/encode/censor_hold.go:103-118`). Direct SQL, not `plugin.Enqueue`. Prompt `align-words-v1`, model `whisperx-source-v1`, priority 40 | `internal/transcription/align_job.go:16-46`, `internal/db/sql/queries/align_words.sql:1-14` |
| `voice_match`, `refine_boundaries`, `comment_classify`, `image_gen` | No | Not referenced from `processIngestJob` | — |

`plugin.Transcribe` (`pkg/plugin/plugin.go:312-314`) queues `transcribe` at priority 160 with an empty prompt. The ingest worker does not call it. `pkg/archive.ImportMaster` does (`pkg/archive/archive.go:66`), then `EnqueueAssetRegenerationJob` with a null scope, which the SQL treats as `'all'` (`archive.go:77`, `job_queries.sql:591`).

`OnArchived` also sets `episode_ready_eligible_at` when the show qualifies (`store.go:59`, `video_queries.sql:287`) and inserts one `domain_events` row `video.created` (`store.go:383-457`). `MaybeReady` / `MaybeEpisodeReady` may emit later events; they do not enqueue word alignment.

Live follow-on comment at `jobs.go:763-765` matches the code: diarize and clip judgment are queued; context is not.

### Word timing: not this ingest pass

The product claim that word timing happens inside the one ingest pass is false in this tree.

What the ingest job **does** produce:

- Cue-level text from a yt-dlp VTT, if one is on disk (`captions.go:148` → `captions.CleanFile`). Stored `video_transcripts.cues` have `start`, `end`, `text`. `Words` is not filled by the VTT parser.
- A `transcribe` **queue row**, and only when no speech was stored and policy/live gates above pass. The ingest process does not run whisper.cpp.

What that later `transcribe` job **does** produce (`cmd/ml/whisper.go`, `cmd/ml/captions.go:24-101`):

- whisper.cpp full JSON (`-ojf`). Optional `-dtw {preset}` when the binary advertises `-dtw` and the model name is a known preset (`whisper.go:109-125, 192-194`). Flash attention is omitted when DTW is on (`whisper.go:134-143, 188-190`).
- `captions.ParseWhisperJSON` keeps per-word `start`, `end`, text (`w` and `text`), and probability (`pkg/captions/parse.go:27-47`, `whisper_json.go:84-103`).
- Those cues are upserted into `video_transcripts` (`source` whisper) and a `.vtt` is written beside the JSON. Word arrays live in the JSON cues column. This is a rewind-ml job after ingest has already succeeded.

What ingest/transcribe enqueue **does not** produce:

- It does not enqueue `align_words`.
- It does not run the stitch censor timer. `censor-word-timing` / `censor-word-timing-v1` is a stitch alignment-job caption and model id (`internal/stitch/censor_word_timing.go:15-29`). `QueueCensorWordTiming` is not called from ingest.
- A succeeded full-file transcribe is reused, and **no new ASR row is inserted**, when coverage already allows success (`>= 0.90` or silence rules) **or any spoken cue already has a word with `end > start`** (`internal/transcription/job_coverage.go:77-126`). Low coverage with **no** word timings does not reuse that success; `EnqueueIfIncomplete` inserts one gap-fill with prompt `asr-v1:retry` (`job_coverage.go:153-221`). That gap-fill is still a second ML job, not work inside `processIngestJob`.
- If the sidecar import stored speech, `needTranscript` is false, so ingest does not enqueue transcribe at all, even when every cue has an empty `words` array.
- `asr-cpu` is a device tag for old ingest rows (`internal/transcription/device.go:5-7`). It is not a word-timestamp flag. JSON output is forced in the ML runner regardless (`whisper.go:336`).

`ReuseExistingFull` also returns a succeeded job when there is **no transcript row yet** (`job_coverage.go:112-114`). A later `plugin.Enqueue` of full-file transcribe can therefore no-op after a succeeded job that stored nothing. That is in `LocalML`, not in the ingest worker. Unverified against a live database; the branch is in source.

## 7. Tables written

| Table | Write | Not written by this path |
| --- | --- | --- |
| `ingest_jobs` | Claim, heartbeat `progress`, `video_id`, succeeded/failed; second row for assets | — |
| `download_jobs` | `video_id` link | Status stays `succeeded` from the downloader |
| `videos` | Insert/upsert metadata, `PublishVideoMedia` (`video_path`, `media`, `thumbnail_path`, `file_hash`, `file_size`), probe, `assets_status`, channel, format, `ingest_open` / `playable_through` / `duration_seconds` from the download role or the duration trigger | No `video_files` |
| `video_transcripts` | Sidecar import during ingest; Whisper later from ML | Word arrays only if the file was Whisper JSON or already stored that way |
| `channels`, channel link rows | `attachChannel` | — |
| `markers` | Chapters / description | Comment markers |
| `video_revisions` | Refresh diffs only | — |
| `face_index_selections` | Auto-select insert | `face_index` job, `face_observations` |
| `ml_jobs` | `transcribe`, `diarize`, live `clip_judgment` under the gates above | `align_words`, `visual_index`, `face_index`, `audio_events`, `context_windows` from this function |
| `domain_events` | `video.created`; `video.download_failed` on media-ingest failure | — |
| `videos.episode_ready_eligible_at` | `MarkEpisodeReadyEligible` inside `OnArchived` | — |

`videos` notify `video_playable` on update of `video_path`, `playable_through`, `duration_seconds`, or `ingest_open` (`00168_capture_lifecycle.sql:5-18`).

## 8. Asset job vs full ingest

| | Media ingest (`asset_scope` null) | Asset job (`asset_scope` set, or no spool) |
| --- | --- | --- |
| Claim flag | `asset_jobs=false` | `asset_jobs=true` |
| Blocked by `ingest_open` | No | Yes |
| Moves spool, remuxes master | Yes | No |
| Publishes playable master | Yes, before hash | No |
| Thumbnail | Yes, in the ingest job | Again, if missing or forced |
| Preview, waveform | No | Yes |
| Seek | No | Deferred to scope `seek` when scope is `all` |
| Whisper | Enqueue only | Enqueue only, and `all` will not replace a finished covered transcript |
| Heartbeat | Yes, usually short | Held for the whole generation (`worker.go:120-123`) |
| Shutdown | Left `processing`; stale heartbeat requeues and **keeps** the attempt | Requeue and refund the attempt |

## X broadcast archive recovery

The asset catchup leader checks one closed, hashed X or Twitter broadcast per minute when candidates exist. It skips held and deleted videos, active downloads and ingest jobs, and broadcasts with a cancelled download. A healthy file receives one check per stored hash and reported replay duration. The worker compares the final public playlist to packets near the physical end of both tracks. This catches both an early but clean MP4 ending and a faststart header whose last packets point beyond EOF.

Only finalized, continuous MPEG-TS playlists with a known replay rendition, one H.264 video track and one AAC track are eligible. The worker verifies a short overlap before fetching the remainder. It requires distinct matching audio packets, matching codec parameters, a common keyframe and matching decoded imagery. The automatic limit is 10,000 fragments and 8 GiB including the overlap. Completed fragments survive interruptions. The remux must pass audio continuity, packet timing, decode and end checks.

Publication checks the source identity and job state under a video row lock. The original survives in `/downloads/.replay-<uuid>-<original hash>/source.bak`. The adjacent `verified.json` permits recovery if the process stops between the file swap and database commit. A successful publication preserves the existing video ID and schedules assets and missing analysis.

Inspect the `archive.tail.reconcile` span in ClickStack and `videos.assets_status._archive_tail`. Transient errors retry after 30 and 60 minutes. Three failures or unsafe evidence set `state=review` with a reason. Check the saved source, playlist and staging directory before manual recovery. The worker never falls back to a complete download.

## 9. Unverified

- No live Postgres row was claimed for this audit. Status transitions are from SQL and the worker, not from a running job.
- `LocalML` reuse when a succeeded transcribe exists and the transcript row is missing (`job_coverage.go:112-114`) was not executed.
- Whether a given archive’s info JSON duration overwrites `CloseVideoIngest`’s probed duration depends on that file’s `info.json`. The SQL assignment is unconditional (`video_queries.sql:81`); the values are not.
- `persistDirToBlob` is a no-op when `plugin.Blobs()` is nil (`blob.go:13-15`). OSS `builtin.Defaults` installs a disk blob; this audit did not start the process.
- Seek level `x-fine` and finer are off unless the runtime setting or env is on. Defaults in `settings.go:107-109` are false.
- `FACE_AUTO_SCAN_ENABLED` default is “not the string false”, so auto-select runs unless that env is `false` (`selection.go:25`). The face **job** still waits for rewind-ml maintenance and a ready face model (`cmd/ml/vision.go:66-68`).
- Asset-catchup and ML maintenance intervals were not timed. Their enqueue conditions are cited; a production queue was not inspected.
- The wiki sequence and the sentence “plugin.Transcribe → ml_jobs” from ingest are stale relative to `jobs.go:744-757` and `plugin.go:312`.
