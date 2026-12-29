# Export and publish: click to file

Read-only audit of the Rewind source on 2026-11-07. Line numbers are from the files read. Flags below are the ones those builders append. They are not a reconstructed command line for one sample job.

Stitch export is live. “Stitch export retirement” is not a replacement encoder. It is `retireOlderExportRevisions` (`internal/encode/stitch.go:2155`): after a newer ready export exists for a project, older ready rows are superseded and their files, `.youtube.json` sidecars, and posters are deleted if the path stays under `EXPORTS_DIR`. A null `project_id` (deleted project) is skipped (`stitch.go:2166-2169`). The loop runs at encoder start and every 5 minutes (`retrySupersededExportCleanupLoop`, `stitch.go:2130`).

The encode role is a goroutine inside `rewind`, not a Compose service. `pkg/rewindapp/run.go:206` calls `encode.Start` when `REWIND_ROLES` includes `encode` (default includes it). `cmd/encoder/main.go:45` also calls `encode.Start`, but the architecture page says Compose does not run that leftover binary. This audit did not re-check the compose command line.

Postgres is the queue. Disk is the output.

## What is live

| Queue | Who inserts | Wake | Who claims | Renderer |
| --- | --- | --- | --- | --- |
| `clip_exports` | `POST /api/clips/:id/exports` → `CreateClipExport` | `pg_notify('clip_exports', id)` | `FindAndLockPendingClipExport` | `processExport` → `ffmpeg.Command.Build` |
| `stitch_jobs` `render_kind=export` with `document_snapshot` | `POST /api/stitch/projects/:id/exports` → `Store.queueRender` | `pg_notify('stitch_jobs', id)` | `FindAndLockPendingStitchJob` | `processCanonicalStitch` → `processStitchBodyWithOutput` → `StitchCommandFPSStrict` |
| `stitch_jobs` one segment `type=multicam`, no snapshot | `POST /api/clips/:clipId/multicam-export` → `CreateStitchJob` | same notify | same export claim | `processMulticam` → `MultiCropCommand` |
| `stitch_jobs` `render_kind` in `frame`,`preview` (and any non-`export`) | same `queueRender` with another kind | same notify, also wakes the frame lane | `FindAndLockPendingStitchFrameJob` | `processStitch` routes `frame` to `processCanonicalFrame`; other non-export kinds with a snapshot still go through `processCanonicalStitch` |

`CreateStitchJob` (`internal/db/sql/queries/stitch_queries.sql:23`) inserts title/format/quality/segments/filters/project only. The only production caller found is `insertMulticamJob` (`cmd/web/handlers/api/clip_api/multicam_queue.go:31-46`). Editor exports use `RenderJobsQueueRender5Args` (`internal/db/sql/queries/hand_internal_stitch_render_jobs.sql:26`), which writes `document_snapshot`, `render_kind`, revision, range, and `output_settings_hash`.

`processStitch` (`internal/encode/stitch.go:349-362`):

- `render_kind == "frame"` → `processCanonicalFrame`
- nonempty `document_snapshot` → `processCanonicalStitch` (converts the snapshot into the legacy segment JSON, then the same body)
- else → `processStitchBody` (legacy JSON, including the multicam envelope)

So a current editor export is the canonical snapshot path. The segment JSON on that row is stored as `'[]'` at insert time; the worker replaces it in memory from the snapshot. The old body remains the ffmpeg implementation.

## Click to row

### Clip

`HandleEnqueueExport` (`cmd/web/handlers/api/clip_api/export_enqueue.go:47`). Route: `cmd/web/internal/web/server.go:621` `POST /api/clips/:id/exports`.

- Session user, clip must exist and be readable.
- Body `format` defaults from runtime `exports.format`. Allowed: `mp4`, `webm`, `gif`.
- Body `variant` or `?variant=`. Allowed: `full`, `cropped`, `crop:<id>`. Default `full`.
- Cut applies the selected crop and scale before the saved clip `filter_stack`. Passing `skip_filters: true` omits the saved stack and keeps the framing. Requests cannot supply a replacement stack.
- Video exports inherit the server word censor. Passing `"censor": {"enabled": false}` skips censoring and its transcript and sound requirements for this export. The Audio tab controls timeline markers separately. Only censored variants get a `censor.VariantName` suffix. GIFs omit the censor.
- Spec JSON stores format, quality (`exports.quality` if empty), filters, and censor (nil for gif or when disabled).
- `FindReusableClipExport` matches the clip, user, format, variant and spec, and checks the clip modification time. If the file exists, SSE says ready and the download URL is `/api/clip-exports/{id}/download`. If the file is missing, `RequeueClipExport` and notify. An in-flight row (`queued`/`processing`, updated in the last 5 minutes) is streamed instead of inserting another.
- Insert status is `'queued'` (`clip_queries.sql:170`). Then `pg_notify('clip_exports', exportID)`.
- The HTTP handler then polls status every 500ms over DataStar SSE for up to 2 hours. That poll is UI only. The worker does not wait on it.

### Stitch editor

`editorExport` → `queueExportRequest` (`cmd/web/handlers/api/stitch_api/editor_render.go:226-258`). Route registered at `editor_render.go:39`: `POST /stitch/projects/:id/exports` on the stitch API group (mounted under `/api`).

`Store.queueRender` (`internal/stitch/render_jobs.go:458`):

- Requires revision and operation key. Priority, if set, must be 1..1000.
- Same `export_operation_key` replays the original job when the request hash matches, including after settings change. A different hash is an idempotency error.
- Export kind can reuse an in-flight or ready job with the same project title and `render_request_hash` when the ready file still exists (`render_jobs.go:561-592`). `fresh` skips ready reuse.
- Otherwise inserts `document_snapshot` (full render envelope), options, hash, range, and settings hash, commits, then `pg_notify('stitch_jobs', id)` (`render_jobs.go:680`).
- Censor alignment is not done on the HTTP request. The comment at `render_jobs.go:474` says the export worker does it after the row exists.

### Multicam clip

`POST /api/clips/:clipId/multicam-export` (`server.go:620`) inserts a `stitch_jobs` row through `CreateStitchJob` and notifies `stitch_jobs` (`multicam_queue.go:45`). No `document_snapshot`. `processStitchBodyWithOutput` detects a single segment with `type=multicam` and calls `processMulticam` (`stitch.go:458-464`).

## Encoder claim and NOTIFY

`encode.Start` (`internal/encode/encode.go:49`):

- `EXPORTS_DIR` env, default `/exports` (`encode.go:60-62`). Creates `{EXPORTS_DIR}/clips`.
- Source root: `plugin.LocalRoot()`, else `DOWNLOADS_DIR`, else `/downloads` (`encode.go:68-73`).
- `LISTEN` channels `clip_exports` and `stitch_jobs` (`encode.go:90-98`). Either payload wakes clip workers or both stitch and frame workers. A stitch payload also signals cancel.
- Spawns 32 `encoderWorker` goroutines, gated by `processing.encoder_workers` via `runtimecfg.WaitWorker`, and 32 `stitchWorker` goroutines. Stitch slots use export-queue concurrency when that limit is higher than `processing.encoder_workers`; automatic concurrency (0) keeps the encoder cap. Spawns 4 `stitchFrameWorker` goroutines, gated by `processing.frame_workers` (default 1).
- Idle poll is 30s (`idlePoll`, `encode.go:31`) if no notification.
- Every 2 minutes: `ResetStuckStitchJobs` and `ResetStuckExports`.
- Startup, unless `REWIND_ENCODER_SKIP_STARTUP_RECOVERY=true`: `ResetStuckExports` (clip rows in `processing` whose `updated_at` is older than 5 minutes go back to `queued`) and `RequeueAllProcessingStitchJobs` (every `processing` stitch row, cancelled excluded, back to `queued`).

### Clip claim

`FindAndLockPendingClipExport` (`internal/db/sql/queries/clip_queries.sql:195`):

- Rows with `status='queued'` and `attempts>=5` are marked `error` with `attempt cap reached before claim` (up to 100 per statement).
- Next row: `queued`, `attempts<5`, `locked_at` null or older than 10 minutes, oldest `created_at`, `FOR UPDATE SKIP LOCKED`.
- Sets `processing`, `locked_by`, `started_at`, `attempts=attempts+1`.
- Returns id, clip_id, created_by, format, variant, spec, clip_updated_at.

Worker id is `encoder-{hostname}` (`encode.go:80`).

### Stitch export claim

`FindAndLockPendingStitchJob` (`stitch_queries.sql:40`):

- Same attempt cap, but only `COALESCE(render_kind,'export')='export'`.
- `export_queue_control` row `id=true AND NOT paused` is `FOR SHARE`. A paused queue makes the claim match nothing.
- Eligible rows are queued exports with fewer than five attempts, no cancel request, no superseding render and a stale or empty lock. A held row waits for its dependency. The claim can recover a current automatic timing repair if the ML worker finished before releasing it. Manual holds stay in place.
- Order: `priority ASC`, `queue_pos ASC NULLS LAST`, export kind before other kinds, shorts before long, `created_at`, `id`.
- `SKIP LOCKED`. Sets `processing` and increments `attempts`.
- Returns segments, `document_snapshot`, revision, render options, kind, range, frame time.

`stitchExportMayClaim` (`stitch.go:2489`) runs before that SQL. It refuses the claim when the queue is paused, when this worker index or the current processing count is at `concurrency`, or when a configured memory floor is not met (`stitchExportClaimAllowed`, `stitch.go:2476`).

Frame/preview claim is separate (`stitch_queries.sql:82`): non-export kinds, oldest `created_at`, no pause gate, no export concurrency cap.

Cancel poll while encoding is 1s (`stitchCancelPoll`, `encode.go:35`).

## Flow

```mermaid
flowchart TB
  subgraph click [HTTP]
    CE["POST /api/clips/:id/exports"]
    SE["POST /api/stitch/projects/:id/exports"]
    MC["POST /api/clips/:clipId/multicam-export"]
    YT["POST /admin/youtube/publish"]
  end

  subgraph pg [Postgres]
    CX[(clip_exports queued)]
    SJ[(stitch_jobs queued)]
    N1["NOTIFY clip_exports"]
    N2["NOTIFY stitch_jobs"]
  end

  subgraph enc [encode role]
    EW[encoderWorker]
    SW[stitchWorker]
    FW[stitchFrameWorker]
  end

  subgraph ff [ffmpeg]
    CLIP["Command.Build clip"]
    ST["StitchCommandFPSStrict"]
    COPY["StitchCopyConcatWithProcess"]
    MULTI["MultiCropCommand"]
    BED["BedArgs censor wav"]
    OV["buildCanonicalOverlayPassArgs"]
  end

  subgraph disk [EXPORTS_DIR default /exports host ./bin/exports]
    CF["clips/clipID/exportID.ext"]
    SF["stitch/jobID.ext"]
  end

  CE --> CX --> N1 --> EW --> CLIP --> CF
  SE --> SJ --> N2 --> SW
  MC --> SJ
  SW --> BED
  SW --> COPY
  SW --> ST
  SW --> MULTI
  ST --> OV --> SF
  COPY --> SF
  MULTI --> SF
  FW -.-> SJ
  YT --> CF
  YT --> SF
  CF --> DL1["GET /api/clip-exports/:id/download"]
  SF --> DL2["GET /api/stitch/:id/download"]
```

## Source bytes

Clip (`processExport`, `encode.go:240-263`):

1. If `videos.video_path` is non-empty, `plugin.MasterSourceAt(ctx, path)`.
2. Else, or if that returned empty and live ingest is not set, `plugin.MasterSource(ctx, videoID)`.
3. Else `findVideoFile`: `{downloadsDir}/{videoID}/{videoID}.video` plus `.webm`, `.mp4`, `.mkv`, `.mov`, `.avi` (`encode.go:46`, `469-476`).

Stitch clip and video segments repeat that lookup (`stitch.go:750-769`). A segment `type=stitch` reads another export file via `resolveExportFile` (`stitch.go:841`). Title cards are lavfi, not a source file (`stitch.go:289-310`).

Seek:

- Clip: input `-ss` at `clips.start_ts`, output `-t` of `clips.duration` (`SeekTo`, `pkg/ffmpeg/ffmpeg.go:231-237`).
- Stitch clip: per input `-ss` at segment start and `-t` of `readDuration` (`stitch.go:313-348`). Speed other than 0 or 1 lengthens the demux window by that factor unless the segment is a layout or has shots (`readDuration`, `stitch.go:1001-1006`). Layout and multicam keep the output span because shot times are already input-relative.

Speed on the graph (`clipVideoNorm`, `stitch.go:1009-1015`): `setpts=(PTS-STARTPTS)/{speed}` when speed is active, then scale/pad/fps. Audio (`stitch.go:449-462`): `atrim` of `quantizedDuration*speed`, then `playbackAtempo` (`stitch.go:1019-1032`), which chains `atempo=2.0` or `atempo=0.5` until the remainder is inside 0.5–2, then `atempo={remainder:.6f}`. Split audio, layout, and shots do not get that atempo.

Split audio (`applySegmentAudio`, `stitch.go:2389-2397`; canonical copy `canonical_segments.go:457-461`): when `audio_split` and `audio_end > audio_start`, a second `-i` of the same file uses `-ss` `audio_start` and `-t` `audio_duration` (`stitch.go:318-330`). Times come from `audio_in_us` / `audio_out_us` on the resolved segment. Placement is `adelay` at `audio_at` inside `splitAudioMix` (`stitch.go:950-981`): each `[aN]adelay={ms}|{ms},apad=whole_dur={total},atrim=end={total}` then `amix=inputs=N:duration=longest:normalize=0:dropout_transition=0`.

Layout (`layoutChains`, `stitch.go:765`): one decoded input, `split`, crop/scale, then `vstack` (`two_speakers`), `hstack`+`vstack` (`screen_hosts`), or `overlay` (`picture_in_picture`, `preserve_scene`). Cover uses `force_original_aspect_ratio=increase` plus `crop`. Contain uses `decrease` plus `pad`.

Multicam inside a normal stitch segment uses `multicamChains` (`stitch.go:661`) ahead of layout. The separate multicam job uses `MultiCropCommand` (`pkg/ffmpeg/multicam.go:16`): one `-ss`/`-t` over the shot span, `[0:v]split=N`, per-shot trim/crop, xfade, fps fixed at 30.

This audit did not open `plugin.MasterSource`. The fallback filename pattern above is what the encoder uses when that call returns an empty path.

## Clip export ffmpeg

`processExport` (`encode.go:217`) writes the planned path first (`UpdateClipExportFilePath`), then builds one `ffmpeg.Command`.

`Command.Build` (`pkg/ffmpeg/ffmpeg.go:70`):

1. `-hide_banner -y`
2. pre-input `-ss {start}`
3. `-threads {decoder}` immediately before each `-i` when an export thread budget is set and that input does not already have `-threads`. Decoder threads = budget/inputCount, clamped 1..4 (`exportDecoderThreads`, `ffmpeg.go:121`).
4. `-i {master}`
5. If a censor bed was attached: `-filter_complex_threads {budget}` then `-filter_complex {MixGraph}` and `-map` of the graph outputs. Otherwise `-vf` joined filters and `-af` joined audio filters.
6. Codec args from the preset, then NVENC options if selected, then `-t {duration}`, metadata, and `-threads {budget}` beside `-c:v libx264` or `libvpx-vp9` only (`withCodecThreads`, `pkg/ffmpeg/export_threads.go:48`).
7. `.mp4`/`.m4a`/`.mov` get `-movflags +faststart`.
8. output path.

`RunWithEncoderRetry` (`pkg/ffmpeg/export_encoder.go:171`) inserts `-progress pipe:1 -nostats` before the first `-i` (`withProgressArgs`, `pkg/ffmpeg/progress.go:34`).

Preset (`ExportPresetForFormat`, `pkg/ffmpeg/codec.go:107`):

| format / quality | video | audio | ext |
| --- | --- | --- | --- |
| default mp4 | `-c:v libx264 -crf 21 -preset medium -pix_fmt yuv420p` | `-c:a aac -b:a 192k -ar 48000 -ac 2` | `.mp4` |
| mp4 `max` | those, then another `-crf 17 -preset slow` appended | same AAC | `.mp4` |
| mp4 `preview` | `-c:v libx264 -crf 30 -preset ultrafast -pix_fmt yuv420p` plus `FastScale` | `-c:a aac -b:a 96k -ar 48000 -ac 2` | `.mp4` |
| webm | `-c:v libvpx-vp9 -crf 24 -b:v 0 -row-mt 1 -pix_fmt yuv420p` | `-c:a libopus -b:a 128k -ac 2` | `.webm` |
| webm `max` | extra `-crf 18` appended after 24 | same Opus | `.webm` |
| webm `preview` | `-c:v libvpx-vp9 -crf 36 -b:v 0 -row-mt 1 -deadline realtime -cpu-used 8 -pix_fmt yuv420p` plus `FastScale` | `-c:a libopus -b:a 64k -ac 2` | `.webm` |
| gif | `-r 15` only | none | `.gif` |

`PresetExportGIF`’s comment about a palette filter is not implemented in `processExport`. No `palettegen` call was found on this path.

`ExportVideoOptions` (`export_encoder.go:21`) appends NVENC only when format is empty or `mp4`, mode is `auto` or `nvenc` (`processing.export_encoder`), quality is not `max`, and `NVENCAvailable` passed a 640x360 smoke encode. Preview: `-c:v h264_nvenc -preset p1 -rc vbr -cq 32 -b:v 0 -pix_fmt yuv420p`. Otherwise: `-c:v h264_nvenc -preset p4 -tune hq -rc vbr -cq 21 -b:v 0 -spatial-aq 1 -temporal-aq 1 -rc-lookahead 8 -profile:v high -pix_fmt yuv420p`. `ResolveEncoderArgs` removes the preceding libx264 `-c:v`, `-crf`, `-preset`, and the extra `-pix_fmt` before ffmpeg runs, so the process sees one video codec. `CPURetryArgs` keeps that libx264 command for an initialization retry. Retry runs only for NVENC init/resource errors (`IsNVENCInitializationError`), after a 2s wait.

If the source probe has audio, `SetFinalExportAudio` (`ffmpeg.go:41`) replaces `-af` with filters minus any `loudnorm`, then `loudnorm=I=-14:TP=-1:LRA=11,aformat=sample_rates=48000:sample_fmts=fltp:channel_layouts=stereo`. The AAC encoder lists 96 kHz first; without the `aformat` pin, loudnorm negotiates 96 kHz. A filter-complex censor mix does not use `-af`. The same tail is inside that graph.

Metadata always includes `encoded_by=Rewind Video Archive` and a `comment`. Title, filter stack, and crop name are added when present.

After ffmpeg: delete the file on failure. Require the file to exist, ffprobe to succeed, and duration ≥ 0.5s. Then `FinishClipExportReady` sets `ready`, size, `progress_pct=100`, clears lock and pid. If `plugin.Blobs()` is set and `LocalPath` says the key is not local, `uploadExportBlob` copies the file to `plugin.VideoKey(videoID, "exports/"+basename)`. Whether the OSS disk blob takes that branch was not read.

Progress writes `progress_pct` at most once a second, capped at 99 until ready (`encode.go:358-385`). PID is stored with `UpdateClipExportPID`.

## Stitch export ffmpeg

`processCanonicalStitchFinalize` (`stitch.go:1319`) unmarshals the snapshot, may hold for word timing, slices a range, builds legacy segments, and calls `processStitchBodyWithPostFinalize`. Global picture filters are not applied twice. Captions stay global (`stitch.go:1345-1347`).

`processStitchBodyWithOutput` (`stitch.go:441`) is the argv site.

Output path, unless frame or proxy: `{EXPORTS_DIR}/stitch/{jobUUID}{ext}` (`stitch.go:903-911`). Frame jobs use the caller path. Proxy uses `pipe:1` and is not the downloadable export.

Copy path (`stitch.go:998-1042`), only when all of these hold: not frame, not proxy, quality is not preview, first clip probed, format is `mp4` or empty, no global video or audio filters, `StitchCopyEligible`, and `StitchNeedsRetimedGraph` is false.

`StitchCopyEligible` (`pkg/ffmpeg/stitch_fast.go:18`) requires hard cuts, at least one clip, every clip has audio, and no layout, shots, censor bed, censor graph, or per-segment filters.

`StitchCopyConcatWithProcess` (`stitch_fast.go:56`) refuses unless the probe video codec is `h264`. Per segment it writes a temp mpegts under `os.MkdirTemp("", "rewind-stitch-")`, then concat-copies.

Title card piece, `titleCardX264Args` (`stitch_fast.go:159`): lavfi video input, title audio input, `-r {fps} -fps_mode cfr -c:v libx264 -threads {budget} -preset medium -crf 18 -pix_fmt yuv420p -profile:v high -level 4.1 -bf 0 -g {gop} -x264-params keyint={gop}:min-keyint={gop}:scenecut=0:force-cfr=1 -color_primaries bt709 -color_trc bt709 -colorspace bt709 -af {titleAudioFilters} -c:a aac -ar {ar} -ac 2 -b:a 192k -t {dur} -shortest -movflags +faststart`. Remux to mpegts: `-c copy -bsf:v h264_mp4toannexb -muxdelay 0 -muxpreload 0 -f mpegts`.

Clip piece, `copyClipMPEGTSArgs` (`stitch_fast.go:257`): `-ss {start} -t {duration} -i {file} -c:v copy -bsf:v h264_mp4toannexb`, then either `-c:a copy` or, if audio filters exist, `-af atrim,asetpts,aresample=48000,aformat=...` plus those filters and `-c:a aac -ar {ar} -ac 2 -b:a 192k`. Then `-avoid_negative_ts make_zero -muxdelay 0 -muxpreload 0 -f mpegts`. If audio filters exist, `snapClipToKeyframe` may move `-ss` back to the previous video keyframe and extend `-t`.

Concat, `stitch_fast.go:109`: `-f concat -safe 0 -i list.txt -c copy -bsf:a aac_adtstoasc -avoid_negative_ts make_zero -movflags +faststart {output}`.

If copy fails, or `CheckExportAVStart` fails, the partial file is removed and the worker re-encodes. That is one fallback, not a queue retry.

Re-encode (`stitch.go:1090-1115`): `StitchCommandFPS` for legacy jobs, `StitchCommandFPSStrict` when `document_snapshot` is set. Both are `stitchCommandFPS` (`pkg/ffmpeg/stitch.go:238`).

Per clip input (`stitch.go:313-354`):

- `-ss {start} -t {readDuration} -i {path}` when audio is in the same file.
- Split audio: that video input, then a second `-ss {audioStart} -t {audioDuration} -i {same path}`.
- No audio: the video input plus `-f lavfi -i anullsrc=r=48000:cl=stereo`.
- Censor bed: extra `-i {wav}`.
- Title: `-f lavfi -i {titleCardLavfi}` and `titleAudioInput`.

Graph (`stitch.go:402-618`), then `-filter_complex_threads` when the budget is positive, `-map [finalv] -map [finala]`, codec args, `-movflags +faststart` for mp4/mov, output path. Hard-cut multi-input jobs raise per-input decoder threads to at least 2 (`stitch.go:647-652`).

Segment video norm (`clipVideoNorm`, `stitch.go:1009`): `setpts=...`, `scale={w}:{h}:flags=lanczos+accurate_rnd:force_original_aspect_ratio=decrease`, `pad={w}:{h}:(ow-iw)/2:(oh-ih)/2`, `fps={fps}`, `format=yuv420p`, `setsar=1`, `settb=expr=1/{fps}`. Canvas is the snapshot width/height/fps when the snapshot decodes (`stitch.go:955-965`). Otherwise the first probed clip is fit inside 1920x1080 and its fps is used if it is between 1 and 120; else 1920x1080 at 30. Preview quality then passes through `PreviewCanvasSize`.

Segment audio: `atrim=end={quantized}`, `asetpts=PTS-STARTPTS`, optional atempo, `aresample=48000,aformat=sample_fmts=fltp:channel_layouts=stereo`, then the segment’s audio filters with loudnorm removed. The final label gets `FinalExportAudioFilters`: loudnorm stripped, then `loudnorm=I=-14:TP=-1:LRA=11` and `aformat=sample_rates=48000:...` (`stitch.go` final audio chain).

Strict cuts append `trim=duration={total},setpts=PTS-STARTPTS` and the matching `atrim` (`stitch.go:582-598`).

Joins: hard cuts use `concat`. Overlaps use `xfade` plus `acrossfade`, or `appendDipToBlack` for dip-to-black (`stitch.go:496-576`). A missing transition duration becomes a two-frame fade (`trDurSec = 2/fps`).

Codec options match the clip preset table, plus metadata `encoded_by` and `comment=Stitched with Rewind ...`, optional title, `ExportThreads`, and `ExportVideoOptions` (`stitch.go:936-952`). Same `RunWithEncoderRetry` / `CPURetryArgs`.

After a successful encode (`stitch.go:1140-1232`): stat, ffprobe, require a video stream, duration ≥ 0.5s, `CheckExportAVStart`. Then the post hook (overlays and caption sidecars). Then, for `render_kind=export`: save censor result, extract poster, measure loudness, `FinishStitchJobReady` (only if still `processing`), store LUFS, write `.youtube.json`. Poster and loudness failures are warnings. Validation failures delete the file and return an error.

Multicam job (`internal/encode/multicam.go:31`) uses the same stitch directory and preset, `MultiCropCommand`, the same retry wrapper, probe duration ≥ 0.5s, then ready, loudness, and the YouTube sidecar. It does not call `CheckExportAVStart`.

### Overlay second pass

`applyCanonicalOverlays` re-encodes the finished file when the snapshot has overlays. Vector overlays (`canonical_overlay_render.go:166`): write an `.ass` beside the output, filter `ass=filename='...'` plus optional `fontsdir`, `canonicalOverlayPassArgs`. Image overlays (`canonical_overlay_render.go:206`): `-loop 1` on the second input and a `filter_complex` of `format=rgba,scale,rotate,colorchannelmixer,overlay=...:enable='between(t,...)'`.

`buildCanonicalOverlayPassArgs` (`canonical_overlay_render.go:259`): same `ExportPresetForFormat` video options. WebM keeps the preset audio codec. Other formats use `-c:a copy`. Then `ExportVideoOptions` and `CPURetryArgs`. The pass is `-hide_banner -loglevel error` plus the command build without its first arg (the leading `-hide_banner` of `Build`). Temp file `.{basename}.overlay-{n}.tmp{ext}`, then rename over the export.

### Poster and loudness

Poster (`export_queue_poster.go:215`): `-hide_banner -loglevel error -y -ss {duration/3} -i {output} -frames:v 1 -vf scale=360:-2 {tmp}`. Stored as `{EXPORTS_DIR}/stitch/{jobID}.poster.png` (`export_queue_poster.go:125`). Failure does not fail the export.

Loudness (`pkg/ffmpeg/loudness_measure.go:16`): `-hide_banner -nostats -i {output} -map 0:a:0 -vn -sn -dn -af ebur128=metadata=1:peak=none,ametadata=mode=print:key=lavfi.r128.I -f null -`. This does not rewrite the file. Timeout or a missing measurement is a warning.

Attempt stderr log: `{EXPORTS_DIR}/stitch/{jobID}.attempt-{unixnano}.log` (`export_queue_logs.go:181`). A tail is stored on the row.

## Censor audio

`pkg/censor/audio.go`.

Tone, one chunk of at most 32 spans (`ToneFilter`, `audio.go:43-54`). Commas inside `between()` are backslash-escaped so the expression can sit in one `-af` or filter chain:

```
aeval=val(ch)*(1-(between(t\,{start:.3f}\,{end:.3f})+...))+0.075*sin(6.28318530718*{hz}*t)*(between(t\,{start:.3f}\,{end:.3f})+...):c=same
```

`hz` outside 200..4000 is forced to 1000 (`audio.go:44-46`). Chunks are joined with commas, so a long list is several `aeval` filters. The constant `6.28318530718` is `2*pi` written out. The `0.075` term is the sine amplitude in the source, not a comment.

Silence (`SilenceFilter`, `audio.go:29-38`):

```
volume=0:enable='between(t\,{start:.3f}\,{end:.3f})+...'
```

Same 32-span chunks, joined with commas.

Clip mode does not use `aeval`. `BedArgs` (`audio.go:179`) writes a wav:

`-hide_banner -y -filter_complex {BedGraph} -map [bed] -t {duration:.3f} -c:a pcm_s16le {temp.wav}`

`BedGraph` (`audio.go:142-174`): `amovie={sample},aformat=sample_fmts=fltp:channel_layouts=stereo,asetpts=PTS-STARTPTS`, `asplit` when more than one span, `anullsrc=r=48000:cl=stereo` gaps, `atrim`/`apad` on the sample, `concat=n=N:v=0:a=1[bed]`. More than 32 spans are several wavs concatenated with `-f concat -safe 0 -i list.txt -c copy` (`censor_export.go:326-360`). Temp wav pattern: `rewind-censor-*.wav`.

Mix into the master:

- Clip export `MixGraph` (`audio.go:264`): duck with `volume=0:enable='...'` or the existing `volume=` chain, bed `atrim`/`aformat`, `amix=inputs=2:duration=first:normalize=0:dropout_transition=0`, then `loudnorm=I=-14:TP=-1:LRA=11,aformat=sample_rates=48000:sample_fmts=fltp:channel_layouts=stereo`. Maps `[vout]` or `0:v`, and `[aout]`.
- Stitch segment (`stitch.go:477-485`): same duck via `censorDuck` (`stitch.go:107`), bed input `atrim` + `aresample=48000,aformat=...`, `amix=inputs=2:duration=first:normalize=0:dropout_transition=0`. Final loudnorm is the global audio filter, not inside this amix.
- Proxy graph uses `BedGraphWithPrefix` in memory (`stitch.go:2422`) instead of a wav file.

Canonical hand marks (`canonical_segments.go:487-498`): silence or tone filters are baked into `AudioFilters`. Clip-mode marks become `ManualCensorSpans` only when audio is not split. Split audio does not keep the bed.

Clip export censor entry is `applyClipExport` (`censor_export.go:367`). Gif, zero duration, or disabled censor skips it. No audio stream skips it with a warning. Missing word timings fail the export unless the probe says the file is speechless or no flagged word exists (`censor_export.go:190-201`). Stitch export censor is `censorJob.apply` on each segment (`stitch.go` around the censoring call used by `appendExpanded`) plus the canonical mark bake above.

The censor preflight checks source measurements for flagged words. Missing or failed placements stop rendering. When an independent measurement is inconclusive, Rewind keeps the existing word mute and reports the occurrence in `unconfirmed_words`. Silence and tone still require a successful check of every interval in the final audio. Censored exports also require a transcript. Unresolved placement remains an error after the repair budget runs out.

The [timing recovery worker](../../internal/encode/stopped_timing.go) also revisits recent Stitch exports stopped by missing or unconfirmed source words. It checks the latest eligible failure within 72 hours on the current revision, using the original censor options. The worker queues up to three cold measurements per pass so longer recordings share the queue. It requires a unique measured match within half a second for every disputed occurrence on the same source. A project on hold, a cancelled request, a newer export or a `needs_attention` decision prevents automatic recovery.

An authorized agent or person can explicitly retry a `needs_attention` export after addressing its failure. Use `retry_stitch_exports` with the job IDs and a reason of 1 to 4000 characters. Run it with `dry_run: true` to check eligibility first. If the same revision already has a queued export blocked by that failure, select the queued ID alone. Rewind releases it in place. Otherwise select the failed job. Rewind records the reason on the shared attempt record and the caller on the retry event. A retry preserves project approval and priority. It cannot take over a running job or release a dependency hold.

A successful recheck records `timing_recovered` once on the original job and returns it to normal preflight. This does not approve, publish or upload anything. Check `export.timing.catchup` in ClickStack for the source and job IDs, disputed count, pending measurements, confirmation and requeue outcome. The `alignment.inference` span tracks the priority, queue delay and audio input. Interactive requests and exports have priority while waiting bulk jobs receive at least one turn in four.

For missing word times on a closed recording with one analysis-ready Whisper transcript, the Stitch worker can [queue a passage repair](../../internal/encode/export_passage.go). It releases its encoder slot and records the dependency as `Checking disputed source words`. The passage includes up to 90 seconds from one source. Concurrent renders can share the same check. Rewind respects source automation holds, cancellation and project revisions. It preserves the saved project and backs up the old transcript before an accepted change. Every dependent render must pass preflight again with its frozen censor settings. Each export can request repair on its first three attempts. An already attempted occurrence on that export cannot keep rescheduling itself. The ClickStack span is `export.timing.repair`.

For disputed English passages up to 20 seconds, the worker can read a little surrounding dialogue with the installed Whisper large-v3 model. It uses a unique three-word match to locate a saved word. When punctuation has joined two speakers' words into one timestamp, the worker can separate the voices on two different source windows. Parakeet must hear the word once on each cut, agree on the next two words, and produce WhisperX measurements whose edges agree within 100 milliseconds. Only the verified word gets the measured interval. The original cue text and the repair backup are retained.

The context read uses `ggml-large-v3.bin` in the configured Whisper model directory. Voice separation uses torchaudio's `CONVTASNET_BASE_LIBRI2MIX` weights at `passage/conv_tasnet_base_libri2mix.pt` under the alignment model directory. The sibling `passage/parakeet/` directory holds the int8 encoder, decoder, vocabulary and configuration from `istupakov/parakeet-tdt-0.6b-v3-onnx`. The worker uses installed assets offline.

## Captions

Burn vs sidecar is `snap.Options.CaptionMode` (`stitch.go:1355-1414`).

- `none` or no captions: no caption file. Overlays still run in the post hook.
- `burn`: `CompileCanonicalCaptions` (`internal/encode/canonical_captions.go:16`) writes ASS to a temp `rewind-stitch-captions-*.ass`. A global filter spec `type=ass` is appended with `filename` and `fontsdir` (`stitch.go:1395-1399`). That becomes an `ass=` filter on the final video chain inside `stitchCommandFPS`. The temp file is removed after the encode. Fonts come from `writeSnapshotFonts`.
- any other mode: the same compiler must accept `srt`, `vtt`, or `ass` (`canonical_captions.go:20-21`). After overlays, the worker writes `{outputPath}.{mode}` (`stitch.go:1411-1413`), for example `....mp4.srt`. A failure of that write fails the job after the video file exists. The post hook runs before `FinishStitchJobReady`, so a sidecar error does not leave the row `ready`.

`CompileCanonicalCaptions` refuses ASS word-highlight cues that are not `alignment=valid` or have no words.

Per-segment burn on the legacy body is `appendBurnCaptions` (`stitch.go:2434`), which calls `ffmpeg.BurnCaptionsFilter`. Canonical exports strip picture filters and put captions on the global chain instead. This audit did not expand `BurnCaptionsFilter`’s exact subtitle filename syntax.

Clip exports do not burn or sidecar captions in `processExport`.

## YouTube

`POST /admin/youtube/publish` (`server.go:526`, handler `cmd/web/handlers/admin/youtube.go:196`).

The form picks `export_id` and `account_id`, plus title, description, comma-separated tags, privacy, `publish_at`, playlist, notify, and `confirm`. The thumbnail form field is not passed. The handler calls `youtube.Publish` with an empty thumbnail string (`youtube.go:234`). `confirm=true` explicitly creates another video regardless of the existing video's visibility. Without it, repeated publish calls return the existing ID and schedule without uploading again. Uploads and reuploads require verified censor timing unless every source show in the rendered file is marked uncensored.

An uploaded stitch stays locked for agent edits at its approved revision. `unlock_uploaded_stitch` and `POST /api/stitch/projects/:id/unlock` return that project to working. The YouTube id, upload rows, review note, and calendar slot stay. People, bots, and MCP use the same unlock. Agents can use `return_stitch_from_review` to withdraw their own pending submissions and edit them again. A reviewer can send work back from Review. An editor can reopen an approval with `return_stitch_to_review` while the project is unscheduled. After unlock, edit and export, then reupload with the existing confirm path. Approval requires a signed-in reviewer on the Review page.

`Publish` (`internal/youtube/publish_policy.go:21`):

- An existing `youtube_uploads` row in `uploaded`, `unknown`, or `uploading` goes straight to the idempotent recorder and does not upload again.
- Subscriber notify requires `publishing.allow_notifications`.
- ffprobe of the export file. Portrait with duration ≤ 180s, or a `#shorts` tag, or an explicit shorts flag, is treated as a Short and must pass `ValidateShortsProbe`. `publishing.shorts_portrait` also requires `ValidatePortraitPreset`.
- Stitch exports must pass `ValidateStitchPublish`. If the caller did not pass a thumbnail, `projectPublishThumbnail` (`thumbnail_repair.go:69`) picks the project cover pin, else the selected rendered `stitch_thumbnails` row, else the newest rendered thumbnail whose `size_preset` is `short` for a Short or `yt`/`long` for a long video (`hand_internal_youtube_thumbnail_repair.sql:7`). The file must be a nonempty JPEG or PNG, at most 2 MiB, under `EXPORTS_DIR`, not a symlink (`validateThumbnailFile`). A missing cover is skipped. It does not block the upload.
- Standalone clip exports have no stored censor verification. They can upload only from a show marked uncensored and when the separate source-link policy permits it. Other clips need a verified Stitch export.
- `ResolveExport` (`publish.go:342`) prefers a `stitch_jobs` row. Non-export render kinds are rejected. Otherwise a ready `clip_exports` row. The returned struct does not set `Export.ChannelID`. The admin handler therefore uses the export channel only if some other filler set it. In this function it stays invalid, so the account’s `channel_id` is the publish channel (`youtube.go:219-221`). The account must match `PickAccount` for that channel.

`publish` (`publish.go:32`) claims `youtube_uploads`, refreshes OAuth, and `Client.Upload` (`internal/youtube/upload.go:74`): resumable session, PUT the file bytes, then `GET /videos?part=processingDetails`. Accepted processing states are `processing` and `succeeded`. Anything else, or a PUT error, is `unknown` because the bytes may have reached YouTube (`ambiguousUploadError`). A pre-upload failure is `failed`.

`applyExtras` (`extras.go:19`) then adds a playlist by name and, if a thumbnail path was resolved, `POST` to `https://www.googleapis.com/upload/youtube/v3/thumbnails/set?videoId=`. A thumbnail or playlist failure is a warning. The video stays uploaded. Empty thumbnail yields the warning `thumbnail was not set: no custom thumbnail supplied`.

`publish` sets `file_deleted_after_upload` false (`publish.go:152`). `cleanupUploadedExport` (`publish.go:305`) can delete the local file after a fingerprint match and a reference check, but nothing in the repo calls it.

A `.youtube.json` sidecar is written beside a finished stitch file (`writeYouTubeSidecar`, `stitch.go:1251`): project title, description, playlist, tags, chapters from `GetStitchYouTubePackaging`. The upload path read in `Client.Upload` sends the form fields from the admin request, not this sidecar. Whether another caller reads the sidecar was not traced. Sidecar write failure does not fail the render.

## Download

| Method and path | Handler | Behavior |
| --- | --- | --- |
| `GET /api/clip-exports/:id/download` | `HandleDownloadExport` `export_download.go:20` | Session, clip read access, status `ready`. Missing file: `RequeueClipExport`, notify `clip_exports`, HTTP 410. Serves `c.Attachment`. Download name `{sanitized title or clip}[-{crop name or cropped}]-{exportID}.{format}`. |
| `GET /api/clip-exports/:id/stream` | `HandleExportStatusStream` | SSE progress, not the media file. |
| `GET` and `HEAD /api/stitch/:id/download` | `HandleStitchDownload` → `handleStitchMedia(..., attachment=true)` `stream.go:42` | Session, bearer, or signed `exp`+`sig`. Status must be `ready`. `http.ServeContent` with `Accept-Ranges: bytes`. Attachment filename `{title or stitch}-{jobUUID}{ext}`. Missing file: 410, no requeue in this handler. |
| `GET` and `HEAD /api/stitch/:id/stream` | `HandleStitchStream` | Same bytes, inline. |
| `GET /api/stitch/:id/poster` | `HandleExportsPoster` | Poster image, not the export. |

Clip download updates `last_accessed_at` and runs an LRU cleanup. Stitch download updates last access only for the attachment route.

`plugin.Blobs()` upload of a clip export, when it happens, does not change these handlers. They open `clip_exports.file_path` on the local filesystem.

## Failure and retry

Clip:

- ffmpeg error, missing output, ffprobe error, or duration under 0.5s: output removed, `FinishClipExportError` sets `status=error` and `last_error`. No automatic requeue.
- Claim itself fails the row at `attempts>=5` before another encode.
- `processing` with `updated_at` older than 5 minutes: `ResetStuckExports` sets `queued` and clears the lock. It does not reset `attempts`. Startup uses that same statement. The 2-minute loop uses it too.
- `RequeueClipExport` (`clip_queries.sql:322`) sets `queued`, clears the path and size, and sets `last_error` to `Requeued: output file was missing`. It does not reset `attempts`. Callers: missing reusable file, missing download file, and admin `POST /admin/exports/:id/requeue`.
- Admin requeue of all errors notifies `clip_exports` with payload `requeue` (`exports_requeue_errors.go`). The worker wakes on any payload.
- NVENC init failure retries once on CPU inside the same claim. Other ffmpeg failures do not.

Stitch:

- ffmpeg, missing file, probe, no video stream, short duration, or A/V start failure: file removed, `FinishStitchJobErrorOwned` only if this worker still owns the row. Lost claim is left alone.
- Cancel: ffmpeg is killed, partial output removed, `AckCancelledStitchJob`. Not marked error.
- Attempt cap 5 on the next claim, same message as clips. A leftover hold reason does not skip the cap or the claim.
- Stuck recovery is 30 minutes without an `updated_at` touch (`ResetStuckStitchJobs`, `stitch_queries.sql:165`). A live worker is expected to touch the row about every 15s. Startup requeues every `processing` stitch row immediately.
- `exportq.Service.Retry` (`internal/exportq/service.go`) requeues `error`, or `cancelled` with no pid and no lock. The retry clears file, size, progress, loudness, log tail and poster path. Only a worker claim increments `attempts`. MCP tools `retry_stitch_exports` and `retry_stitch_export` call this. The export queue UI posts through `HandleExportsQueue`.
- Admin `RequeueStitchJob` (`stitch_queries.sql:524`) sets `queued` and `last_error='Requeued by admin'` and does not increment or clear `attempts`.
- Copy-concat failure re-encodes in the same claim.
- Disk floor: `checkExportWriteVolumes` checks `EXPORTS_DIR` and the temp dir against `storage.exports_min_free_bytes` and `storage.exports_min_free_percent` before work (`encode.go:429`).
- Superseded ready files are deleted by the retirement loop, not by the downloader.

## Output paths

`EXPORTS_DIR` defaults to `/exports` (`encode.go:60-62`, `youtube.exportRoot`). Compose bind-mounts `./bin/exports` onto `/exports` for `rewind` and `rewind-ml` (`docker-compose.yml` exports entries). The encoder writes the container path. The host sees the same files under `./bin/exports`.

| Path | Writer | When |
| --- | --- | --- |
| `{EXPORTS_DIR}/clips/{clipUUID}/{exportUUID}.mp4` or `.webm` or `.gif` | `processExport` | clip export |
| `{EXPORTS_DIR}/stitch/{jobUUID}.mp4` or `.webm` or `.gif` | `processStitchBodyWithOutput`, `processMulticam` | stitch and multicam jobs |
| `{EXPORTS_DIR}/stitch/{jobUUID}.poster.png` | `extractReadyExportPoster` | ready export kind. Failure is a warning |
| `{EXPORTS_DIR}/stitch/{jobUUID}{ext}.youtube.json` | `writeYouTubeSidecar` | after ready. Stem is the media path without its extension, then `.youtube.json` |
| `{outputPath}.srt` or `.vtt` or `.ass` | canonical post hook | caption mode other than `burn` and `none` |
| `{EXPORTS_DIR}/stitch/{jobUUID}.attempt-{unixnano}.log` | `beginExportAttemptLog` | every stitch attempt that can create the file |
| `{dir}/.{basename}.overlay-{n}.ass` and `.{basename}.overlay-{n}.tmp{ext}` | overlay pass | removed or renamed before ready |
| OS temp `rewind-censor-*.wav` | `writeCensorBed` | removed after ffmpeg |
| OS temp `rewind-stitch-captions-*.ass` | burn captions | removed after encode |
| OS temp dir `rewind-stitch-*` | copy-concat parts | removed after concat |

`file_path` on the row is the absolute path inside the container (`/exports/...`), stored before encode for clips and at ready time for stitch (`FinishStitchJobReady` writes `file_path`).

## Unverified

- `plugin.MasterSource` / `MasterSourceAt` return path and whether a live tenant downloads a remote master or only opens a local file.
- OSS `plugin.Blobs().LocalPath` for `exports/{basename}`: the clip worker uploads only when that says the key is not local. The call site was read. The disk blob implementation was not.
- Exact `ffmpeg.BurnCaptionsFilter` string for legacy per-segment burn.
- `processCanonicalFrame` argv. It is the frame lane, not the downloadable export.
- Whether any publisher reads `.youtube.json`. `Client.Upload` uses the HTTP form fields.
- `cleanupUploadedExport` is unused. Nothing in the upload function deletes the file. A later queue action might. That caller was not found.
- `ResolveExport` does not fill `ChannelID`. If a stitch project has a channel, this publish path does not copy it onto the export struct.
- `FastScale`’s exact scaler flag string was not opened.
- `CheckExportAVStart`’s ffprobe arguments were not opened. The stitch body treats a non-nil error as a failed export and deletes the file.
- Compose `command:` for the `rewind` service was not re-read in this pass. The wiki architecture page says one process with `REWIND_ROLES`. `encode.Start` is what that role runs.
- GIF palette quality. The preset comment is not matched by code on the clip or stitch path.
- Duplicate `-crf` / `-preset` / `-c:v` when `max` or NVENC appends a second value. The slices append both. Which value ffmpeg keeps is ffmpeg’s rule, not something this repo selects in one place.
