# Editing surfaces: stored documents and preview bytes

Read-only audit of the Rewind source. No repo files were changed. Export encode (ffmpeg) is out of scope except where an edit decides what the live preview plays. Line numbers are from the tree read for this audit.

Live stitch preview does not write a new media file. The browser plays existing source bytes (`/api/videos/:id/stream` or `/api/stitch/:export/stream`) and draws captions, crops, and bleeps in the DOM and Web Audio. The stitch document stores the edit. Transcript cue JSON is a separate store the preview reads, and one alignment kind writes back into it.

## Edit → stored document → preview bytes

```mermaid
flowchart TD
  subgraph stitchUI [Stitch browser]
    page["GET /stitch/:id<br/>empty timeline shell"]
    events["GET /api/stitch/projects/:id/events"]
    cmd["POST /api/stitch/projects/:id/commands<br/>undo / redo"]
  end

  subgraph store [Postgres]
    doc["stitch_projects.document jsonb<br/>revision, undo_stack, redo_stack, title"]
    edits["stitch_edits<br/>before_document, after_document, operations"]
    jobs["stitch_alignment_jobs"]
    cues["video_transcripts.cues jsonb"]
  end

  subgraph preview [Preview bytes in the browser]
    html["StitchLivePreview DOM<br/>data-source-url, data-live-bleep, data-live-word"]
    media["HTML5 video src = source stream<br/>existing file bytes"]
    audio["Web Audio: mute source<br/>tone oscillator, uploaded clip, or silence"]
  end

  page --> events
  events --> LiveTimeline
  cmd --> Commit
  Commit --> Apply
  Apply --> doc
  Commit --> edits
  Commit -->|"request_alignment only"| jobs
  LiveTimeline --> ProjectTimeline
  ProjectTimeline -->|"reads cues"| cues
  ProjectTimeline --> html
  html --> media
  html --> audio
  LiveTimeline -->|"WordTimingVideoIDs non-empty"| jobs
  jobs -->|"caption_id = censor-word-timing"| AlignCues
  AlignCues -->|"CAS update cues"| cues
  jobs -->|"other caption_id"| ApplyWords
  ApplyWords -->|"upsert_caption words"| doc

  subgraph cut [Cut editor]
    cutPage["GET /videos/:id/cut"]
    cutSave["PUT /api/clips/:id"]
    clips["clips.start_ts, end_ts, filter_stack, crops, shot_list"]
    cutVid["video src /api/videos/:id/stream"]
    css["CSS filter + Web Audio graph"]
  end
  cutPage --> cutVid
  cutSave --> clips
  clips --> css
  css --> cutVid
```

## Route table

Page routes are on the Echo root. JSON and DataStar routes under `/api` come from `apiGroup` unless noted. Thumbnail page routes are mounted on `s.Group("/stitch")`, so they are `/stitch/...`, not `/api/stitch/...` (`cmd/web/internal/web/server.go:772-777`).

| Surface | Method and path | Handler | What it writes |
|---|---|---|---|
| Stitch library | `GET /stitch` | `content.HandleStitchLibrary` `server.go:824` | none |
| Stitch review gallery | `GET /review` | `content.HandleStitchReviewGallery` | none |
| Stitch review queue | `GET /review/queue` | `content.HandleStitchReview` | may insert `stitch_alignment_jobs` via `LiveTimeline` when a preview loads |
| Approved review gallery | `GET /review/approved` | `content.HandleStitchReviewApproved` | none |
| Stitch editor page | `GET /stitch/:id` | `content.HandleStitchEditor` `server.go:828` | `Enable` may migrate the document; does not build the timeline |
| Editor events | `GET /api/stitch/projects/:id/events` | `editorEvents` `editor.go:53,1344` | may queue censor word timing |
| Editor commands | `POST /api/stitch/projects/:id/commands` | `editorCommands` `editor.go:47,928` | `stitch_projects` + `stitch_edits`; alignment op also `stitch_alignment_jobs` |
| Undo / redo | `POST .../undo`, `POST .../redo` | `editorUndo` / `editorRedo` `editor.go:48-49,1055` | new revision restoring a snapshot |
| Document fragment | `GET .../document` | `editorDocument` `editor.go:40` | none (`editorPatch` on GET does not call `LiveTimeline`) |
| Settings / overlays / inspector / sources / history | GET under `.../projects/:id/` | `RegisterEditor` `editor.go:40-53` | none |
| Copy project | `POST .../copy` | `HandleCopyProject` | not re-read; same store family |
| YouTube fields | `PUT .../youtube` | `editorYouTube` | not line-traced |
| Censor sound upload | `POST .../censor-audio` | `editorCensorAudioUpload` `editor.go:54` | file under `audiobeds.Dir()`, no SQL, no document commit |
| Caption alignment | `POST .../captions/:captionID/alignment` | `alignmentRequestHandler` `alignment_editor.go:14` | `QueueAlignment` → `Commit` of `request_alignment` |
| Alignment status | `GET .../alignment/:jobID` | `alignmentStatusHandler` `alignment_editor.go:15` | none |
| Caption preset | `POST .../captions/save-preset` | `captionPresetSave` `caption_preview.go:46` | `INSERT caption_presets` |
| Create project | `POST /api/stitch/projects` | `HandleCreateProject` `server.go:794` | new `stitch_projects` row; create SQL not re-opened |
| Cut page | `GET /videos/:id/cut` | `content.HandleVideoCutPage` `server.go:932` | none |
| Create clip | `POST /api/videos/:id/clips` | `video_api.HandleClipsCreate` `server.go:595` | `INSERT clips` |
| Save clip | `PUT /api/clips/:id` | `clip_api.HandleUpdate` `server.go:610` | `clips` timing, title, description, color, `filter_stack` |
| Crops | `POST/PUT/DELETE /api/clips/:clipId/crops...` | `HandleCropCreate/Update/Delete` `server.go:616-618` | `clips.crops` |
| Shot list | `PUT /api/clips/:clipId/shot-list` | `HandleShotListUpdate` `server.go:619` | `clips.shot_list` |
| Waveform | `GET /api/videos/:id/waveform/waveform.json` and `peaks.i16` | `server.go:547-548` | read-only; silence snap uses peaks |
| Source stream | `GET /api/videos/:id/stream` | used as `<source>` and stitch `SourceURL` | the bytes the preview plays |
| Deadzone | `POST /api/videos/:id/deadzone` | `HandleVideoDeadzone` `server.go:600` | transcript cues and related sample rows; video file stays |
| Thumbnail page | `GET /stitch/projects/:id/thumbnail` | `thumbnail.go:41` | none |
| Thumbnail layers | `POST/PATCH/DELETE /stitch/thumbnails/:tid/layers...` | `thumbnail.go:45-47` | `stitch_thumbnails.spec` via `Mutate` |
| Thumbnail render | `POST /stitch/thumbnails/:tid/render` | `thumbnail.go:52` | JPEG asset + render row |
| Thumbnail preview | `GET /stitch/thumbnails/:tid/preview.jpg` | `thumbnail.go:58,1461` | JPEG response only; spec unchanged |
| Show notes page | `GET /show-notes/:id` | `server.go:831` | none on GET |
| Show note document | `GET /api/show-notes/:id/document/:room` | Yjs websocket `server.go:670` | markdown projection and references |
| Show note metadata | `PUT /api/show-notes/:id` | `HandleUpdateShowNote` `server.go:682` | title / description / live flag; body not re-opened |
| Scene | `POST /api/show-notes/:id/scene/set` | `HandleSetScene` `server.go:689` | `show_notes.scene_state` |
| Materialize reference | `POST .../references/:referenceId/materialize` | `server.go:677` | clip insert path not line-traced |

`stitch_api.RegisterEditor` is mounted at `server.go:766`. Media, safe-zone HTML, YouTube HTML, render-job HTML, and export HTML routes exist on the same group (`editor.go:38-56`, `server.go:771`). Their bodies were not treated as preview-byte writers.

MCP `stitch_apply` is the same `Store.Commit`. With `snap_silence` it calls `CommitApplied` (`internal/mcp/stitch_editor.go:183`). That is not a second document model.

## Stitch document

`stitch.Document` version 1 lives in `stitch_projects.document` (`internal/stitch/model.go:17-33`).

| JSON field | Role |
|---|---|
| `segments[]` | timeline clips: `video_id`, `start_us`, `source_in_us`, `duration_us`, layout, crops, shots, `look`, speed, audio split (`model.go:43-71`) |
| `captions[]` | cue text, `start_us`/`end_us`, optional `words[]` with their own `start_us`/`end_us`, alignment fields (`model.go:171-191`) |
| `overlays[]` | timed DOM layers (`model.go:233-254`) |
| `censor_marks[]` | hand-placed bleep ranges on the project timeline (`model.go:35-42`) |
| `settings` | quality, format, caption mode, `settings.censor` (`*censor.Options`), `settings.picture` (`model.go:263-276`) |
| `timing_links`, `position_groups` | grouped moves |

`settings.crop` and `settings.look` JSON stay unsupported. `settings.picture` is the project look the model comment says is burned into the export (`model.go:271-272`). Live preview CSS from `stitchVideoStyle` is crop geometry only: `left`, `top`, `width`, `height`, `object-fit:fill` (`cmd/web/templates/stitch_live_preview_templ.go:1462-1479`). Playback assigns that string at `static/js/lib/stitch-live-playback.js:274`. No playback path applies `Settings.Picture` as a CSS filter. That was checked in `stitch-live-playback.js` and `stitch_live_preview.templ`.

### Opening the editor

`HandleStitchEditor` (`cmd/web/handlers/content/stitch.go:471-558`) loads the snapshot, calls `Store.Enable` when the editor is disabled and the viewer can write (`stitch.go:503-506`), then renders an empty `stitch.Timeline{}` with `StitchWorkspacePreviewPending` (`stitch.go:528-531`). The comment at `stitch.go:528-529` says the event stream builds the live timeline. This handler does not call `LiveTimeline`, `QueueCensorWordTiming`, or `EnqueueTranscription`.

The workspace shell opens the event stream itself:

`cmd/web/templates/stitch_workspace.templ:27` — `data-init` GETs `/api/stitch/projects/{id}/events`.

`editorEvents` (`editor.go:1344-1462`) on connect calls `write` → `editorPatch` (GET, so `editorPatch` skips timeline) and then `LiveTimeline` directly (`editor.go:1420-1432`). A normal browser open therefore queues censor word timing from the event stream, not from the page handler.

`editorPatch` calls `LiveTimeline` only when the request is POST and the path ends in `/commands`, `/undo`, or `/redo` (`editor.go:245-256`). `GET .../document` does not.

Review uses the same builder. `stitchReviewLive` unmarshals `stitch_projects.document` and calls `LiveTimeline`. Opening a preview on `/review/queue` can queue the same censor job. The `/review` gallery does not. Neither enqueues a transcribe.

### Command → commit

`editorCommands` (`editor.go:928-1014`) turns one UI action into one `stitch.Operation`, then `Store.Commit`. `import_captions` uses `Store.ImportCaptions` (`editor.go:945-957`) instead of the generic form. Import's transcript-to-caption word copy was not re-read.

`editorFormOperation` (`editor.go:573-662`):

- `update_caption` copies the existing `Caption`, including `Words`, and replaces text and start/end (`editor.go:591-605`).
- `add_caption` creates a caption with text and a range and no words (`editor.go:608-616`).
- `set_settings` writes censor choice `default|off|silence|tone|clip`. `default` stores `settings.censor = nil` (`editor.go:625-649`). Optional `look_preset` writes `settings.picture` (`editor.go:651-660`).
- `update_caption_style` keeps the caption object, so words stay unless start/end change (`editor.go:669-682` and the clear rule below).

`upsert_caption` in `Apply` (`internal/stitch/operations.go:660-693`): if an existing caption's text, start, end, or language changes, `Words`, `Alignment`, and `AlignmentKey` are cleared. The editor does not write new per-word times. Changing the cue text or span discards stored word times. `split_caption` clears words on both halves (`operations.go:708-722`).

`request_alignment` (`operations.go:439-448`) sets `Alignment = "pending"` and `AlignmentKey` to sha256 of caption id, source video, source window, text, timeline window, language, and model.

`upsert_censor_mark` / `delete_censor_mark` (`operations.go:1029-1040`) edit `document.censor_marks`. The form builds those ops at `editor.go:496-507`.

`Store.Commit` (`internal/stitch/store.go:879-884`) calls `commit` (`store.go:458-698`):

1. Idempotent replay when `stitch_edits.operation_key` matches and `request_hash` matches (`store.go:511-549`).
2. `Apply` in memory (`store.go:584`).
3. For each `request_alignment`: insert `stitch_alignment_jobs` via `StoreCommit3` when no row exists (`store.go:619-625`), retry an `error` row via `StoreCommit5` (`store.go:628-635`), or copy a completed cached result onto the caption in the same document (`store.go:637-662`).
4. `StoreCommit7` inserts `stitch_edits` (`hand_internal_stitch_store.sql:53-54`): `before_document`, `after_document`, `operations`, `changed_ids`, `request_hash`, `revision`, actor, summary, kind.
5. `StoreCommit8` updates `stitch_projects` (`hand_internal_stitch_store.sql:57-58`): `document`, `revision`, `undo_stack` append, `redo_stack` cleared, `title`. A revision move also clears an `upload` review mark when the revision no longer matches `upload_ready_revision`.
6. `StoreCommit9` notifies `stitch_projects_changed` (`store.go:690-697`).

Undo and redo (`store.go:985-1000`, `historyMove` at `1002`) write a new revision whose document is the prior snapshot. Stack SQL is `StoreHistoryMove` in the same query file (`UPDATE stitch_projects ... undo_stack/redo_stack` around line 90 of `hand_internal_stitch_store.sql`). The Go assignment of which stack entry is restored continues past `store.go:1097` and was not re-read line by line.

`Enable` migrates a legacy segments JSON into `document` with `document_version=1` (`hand_internal_stitch_store.sql:22`, called from `HandleStitchEditor` when the editor is disabled).

Operation names `Apply` accepts are `OperationCatalog` (`operations.go:96-138`): segment insert/trim/move/split, captions, overlays, settings, audio split/slip/roll/slide, censor marks, `request_alignment`, teaser caption styling.

## How preview decides what plays

`LiveTimeline` (`cmd/web/handlers/api/stitch_api/live_preview.go:26-154`):

1. Resolves project censor settings against the runtime default (`live_preview.go:33-37`).
2. Loads probe title and dimensions per source video (`live_preview.go:43-88`).
3. When censor is enabled, loads cues with `GetRepairedVideoTranscriptCues`, falling back to `GetVideoTranscriptCues` (`live_preview.go:104-107`). Both select `video_transcripts.cues` (`video_transcript_queries.sql:52-58`, `generation_retry.sql:27-33`).
4. Clips cue JSON to source windows with pad `previewCuePad = 2.0` seconds (`live_preview.go:115-116,156-158`). The comment says censor pad itself is at most half a second; the 2 second pad is which cues are loaded, not the beep pad.
5. `ProjectTimelineWithSources` with `LenientWordTiming: true` (`live_preview.go:131`).
6. If `timeline.WordTimingVideoIDs` is non-empty, queues **only the first** video id (`live_preview.go:136-139`).
7. Clip mode looks up the audio bed and sets `timeline.CensorClipID` (`live_preview.go:141-147`).

`projectTimeline` (`internal/stitch/timeline.go:186-344`):

- Source URL is `/api/videos/{id}/stream` or `/api/stitch/{exportJobID}/stream` (`timeline.go:194`, `timelineSourceURL` at `346-353`).
- Captions are clipped to their segment. Preview caption text and word text are masked when censor is on (`timeline.go:253-262`). Word times on the caption are kept and clipped (`timeline.go:251`, `clipCaptionWords` at `568`).
- Each audible source cut calls `ResolveCensorCut` (`timeline.go:309-317`).
- Missing timings with `LenientWordTiming` record the video id and continue (`timeline.go:280-307`, note text `timeline.go:121-122`). They do not stop playback.
- Manual `CensorMarks` are appended as intervals with `Manual: true` (`timeline.go:326-334`).
- If any manual mark exists and `CensorMode` is still empty, mode becomes `tone` at 1000 Hz (`timeline.go:336-340`).

`ResolveCensorCut` (`timeline.go:522-550`) calls `censor.WordHits` then `censor.Place` per hit. Untimed hits that overlap the cut are listed on `Unaligned`, which causes `noteWordTimingVideo` (`timeline.go:314-315`).

### Timed word vs cue span

`censor.Place` (`pkg/censor/align.go:252-290`):

- A timed (`hit.Aligned`) word uses that word's own start and end, mapped through the cut as export offset plus (source time − cut source start), expanded by pad, clamped to the cut (`align.go:253-256`, branch `align.go:275-276`).
- An unaligned hit uses `coveredBeep` (`align.go:277-278`, `394-411`), which calls `paddedCutRange` with pad **0** (`align.go:396`).
- `untimedSourceSpan` (`align.go:414-424`): cue start/end when that span is usable; otherwise the nearest timed words stored on the hit; otherwise the whole cut's source read.

The preview DOM does not branch on timed vs untimed. `stitch_live_preview.templ:116-118` emits `data-live-bleep` with `data-start-us` and `data-end-us` only. `TimelineCensorInterval.Untimed` is not copied into the player.

`stitch-live-playback.js`:

- Merges overlapping bleeps by start/end (`133-145`).
- `syncAudio` mutes the source `<video>` while a bleep is active (`196-217`, `muted = !audible || this.muted || bleeping`).
- `paint` (`572-593`): word highlight uses `data-live-word` start/end (`584`). Then mute, and:
  - `censorMode === 'tone'` → oscillator at `dataset.censorToneHz` or 1000, gain 0.075 (`591`, `startTone` `662-673`).
  - `censorMode === 'clip'` → `fetch(/api/audio/{id}/file)` and play the decoded buffer for the interval (`592`, `startCensorClip` `644-659`, `loadCensorClip` `596-604`).
  - any other mode, including silence, only mutes (`593` cancels the tone).

Uploaded censor audio is a file named `censor-{uuid}{ext}` under `audiobeds.Dir()` (`editor_censor_audio.go:20-86`). Extensions: ogg, oga, mp3, wav, flac, m4a, aac, opus. Max 40 MB. The handler re-renders the settings fragment. It does not insert a row and does not commit `settings.censor`. The project points at the file only when a later `set_settings` saves `censor_clip`.

## `stitch_alignment_jobs`

Two kinds share the table. Unique key is `(project_id, alignment_key)` (migration `00082` was described in prior schema reads; the conflict target is the SQL in `censor_word_timing.go:55`).

### Kind 1 — censor word timing

- Insert: `QueueCensorWordTiming` (`internal/stitch/censor_word_timing.go:26-66`).
- `caption_id` = `censor-word-timing`, `model_version` = `censor-word-timing-v1`, `alignment_key` = `censor-word-timing`, text `censor word timing`.
- Pending or processing rows are left alone. `error` or `completed` rows older than 2 minutes are reset to pending.
- Notifies `stitch_alignment_jobs_changed` (`censor_word_timing.go:62`).

Worker (`internal/stitch/alignment_runtime.go:33-105`):

- `StartAlignmentWorker` loops `runAlignmentWorkerOnce`.
- If `claim.CaptionID == CensorWordTimingCaption`, it runs `RunCensorWordTimingJob` (`alignment_runtime.go:41-44`).
- On success it calls `FinishAlignmentJob` with status `completed` and does **not** call `ApplyAlignmentResult` (`alignment_runtime.go:96-98`).
- `FinishAlignmentJob` (`alignment_worker.go:121-128`) updates the job row only. Comment: persists a worker result without changing the editor document.

`RunCensorWordTimingJob` (`censor_word_timing.go:68-97`) loads the project, resolves censor settings, and calls `AlignExportCensorCues`. That writes `video_transcripts.cues`, not the project document.

`AlignExportCensorCues` (`internal/stitch/censor_alignment.go:50-157`):

- Comment: queueing does not call this; alignment runs outside the transaction; updates use JSONB compare-and-swap.
- Selects flagged cues that still need times (`selectCensorAlignmentCues`, called at `82` and `147`).
- CAS: `UPDATE video_transcripts SET cues=$2::jsonb WHERE id=$1 AND cues=$3::jsonb` (`hand_internal_stitch_censor_alignment.sql:6`, invoked at `censor_alignment.go:117`).
- If the row changed and the fresh cues still need alignment, it returns an error telling the caller to retry (`censor_alignment.go:151-152`). It does not overwrite a transcript that moved.

Callers of `QueueCensorWordTiming`:

- Preview: `live_preview.go:137`.
- Export worker: `internal/encode/stitch.go:1280-1312` (`ensureExportCensorWordTiming`) queues and then calls `AlignExportCensorCues` in the same export attempt. That path is export, not opening the editor.

### Kind 2 — caption / teaser whisperx

- HTTP `POST .../captions/:captionID/alignment` calls `Store.QueueAlignment` with the request's `model_version` (`alignment_editor.go:27-44`). Returns 202.
- `Store.Commit` is the insert (`store.go:592-625`, SQL `StoreCommit3` at `hand_internal_stitch_store.sql:37-38`). Columns include `caption_id`, language, `model_version`, source video and source window, timeline window, text, `alignment_key`, status `pending`.
- Teaser formatting builds `request_alignment` ops with `ModelVersion: "whisperx"` when chunk words, karaoke, or word highlight is on and the caption is not already `valid` (`internal/stitch/teaser_captions.go:867-885`). Comment: dry runs stay in memory; `Store.Commit` is the only queue writer.

Worker for a normal caption (`alignment_runtime.go:46-104`):

- Loads the source `videos.video_path`.
- Single caption: `client.Align` on that audio path and source window (`alignment_runtime.go:89`).
- Group: `prepareCaptionAlignmentGroup` / `runCaptionAlignmentGroup` (`alignment_runtime.go:77-87`).
- Apply calls `ApplyAlignmentResult` (`alignment_runtime.go:99-103`).

`ApplyAlignmentResult` (`alignment_apply.go:29-167`) writes the project caption, not `video_transcripts`:

- Stale key, text, or window: job result stored, document unchanged (`alignment_apply.go:108-110`).
- Invalid: `upsert_caption` with `Words` cleared and `Alignment` set to the result state (`alignment_apply.go:121-128`).
- Valid relative words: `Words` are `caption.StartUS + word offset` (`alignment_apply.go:143-153`), then `Commit` of `upsert_caption`.
- Valid `SourceWords`: `captionFromSourceWords`, then two `upsert_caption` ops in one commit so the timing change does not wipe the new words (`alignment_apply.go:132-161`).
- Group: `applyCaptionAlignmentGroup` may `move_segment` and `trim_segment`, then double `upsert_caption` per caption, then `Commit` (`alignment_group.go:133-167`). `completeCaptionAlignmentGroup` writes each sibling job's `result` JSON with that caption's `SourceWords` slice (`alignment_group.go:170-186`).

### Does open or preview enqueue transcribe?

`EnqueueTranscription` is called from `pkg/plugin/builtin/ml.go:85` and tests. It is not called from `HandleStitchEditor`, `editorEvents`, `LiveTimeline`, or `stitchReviewLive`. Opening a stitch project or its preview does not start a transcribe job. It can insert one `censor-word-timing` alignment job when the built timeline reports missing word times.

## Cut editor and clip editor

Page: `GET /videos/:id/cut` (`server.go:932`). Root marker `data-cut-page` (`cmd/web/templates/video_cut.templ:21`).

Preview bytes: `CutVideoPane` plays `<source src="/api/videos/{id}/stream">` plus `captions.vtt` (`cmd/web/templates/video_cut_components.templ:22-30`). Filters do not re-encode that file.

`FilterPreviewEngine` (`static/js/lib/filter-preview-engine.js:1-50`) sets `video.style.filter`, `video.style.transform`, playback rate, mute, DOM overlays, and `AudioPreviewGraph`. The cut page bridges the signal at `video_cut.templ:250`. `cut-page.js` `applyFilterStack` is at `663`. The same stack is stored on save.

Silence snap is client-only until save:

- Toggle UI `video_cut.templ:200-209`.
- `localStorage` key `cut-editor-silence-snap` (`static/js/cut-page.js:57,528-529`).
- Radius `SILENCE_SNAP_RADIUS = 1` second (`static/js/lib/silence-snap.js:2-4`).
- Snap uses waveform quiet gaps (`cut-page.js:502-503` calls `nearestSnapCandidate`). Peaks come from `GET /api/videos/:id/waveform/waveform.json` and `peaks.i16` (`static/js/lib/waveform-renderer.js:97-105`, routes `server.go:547-548`).
- The snap toggle does not write SQL. SAVE sends the snapped in/out as clip times.

Save: `PUT /api/clips/{id}` (`video_cut.templ:230`). Autosave clicks the same PUT (`video_cut.templ:260-263`). Comment in `HandleUpdate` says this is the single write path and there is no separate autosave writer (`cmd/web/handlers/api/clip_api/update.go:47-49`). The comment and the template both exist: the button and the autosave trigger call the same handler.

`UpdateClip` (`internal/db/sql/queries/clip_queries.sql:33-46`, called at `update.go:124-134`) writes `start_ts`, `end_ts`, `duration`, `title`, `description`, `color`, `tags` (handler passes nil tags), `filter_stack`.

Create: `POST /api/videos/:id/clips` (`video_cut.templ:258`, `server.go:595`) → `HandleClipsCreate` → `CreateClip` (`cmd/web/handlers/api/video_api/clips_create.go:97`, SQL `clip_queries.sql:10-31`). Insert columns: `video_id`, `start_ts`, `end_ts`, `duration`, `title`, `description`, `color`, `tags`, `created_by`. `filter_stack` and `crops` are not in that insert.

Crops: `UpdateClipCrops` sets `clips.crops` (`clip_queries.sql:48-52`). Call sites `crop_create.go:80`, `crop_update.go:77`, `crop_delete.go:54`.

Shot list: `HandleShotListUpdate` calls `UpdateClipShotList` (`shot_list.go:49`), SQL sets `clips.shot_list` (`clip_queries.sql:60-64`).

Stitch browser JS has no silence-snap match. Stitch snap is MCP `stitch_apply` `snap_silence` → `CommitApplied` (`internal/mcp/stitch_editor.go:30,183`). The tool text says it moves `trim_segment` and `insert_segment` onto the nearest quiet gap, default 1 second, the same gaps as the cut editor (`stitch_editor.go:321`). The gap-detection function body was not re-opened.

The cut page also has an export censor panel (transcript, silence/tone/uploaded sound). That panel enqueues export (`POST /api/clips/:id/exports`, `server.go:621`). It is not the stitch live bleep player. Whether it mutes the cut `<video>` during preview was not verified; the verified preview mute path is stitch `syncAudio`.

## Caption editing and word times

No stitch form field writes `Caption.Word.StartUS` / `EndUS`. The controls expose cue `caption_start_us` / `caption_end_us` (`stitch_editor_controls.templ:166`) and `caption_start_seconds` / `caption_end_seconds` (`stitch_editor_settings.templ:341`). Style fields include chunk size, not per-word times (`stitch_editor_settings.templ:380`).

Word times on a stitch caption change when:

- `ApplyAlignmentResult` or a cached completed alignment result writes `Words` (`alignment_apply.go:143-161`, `store.go:637-660`).
- `upsert_caption` clears them when text, start, end, or language changes (`operations.go:685-690`).
- `split_caption` clears them (`operations.go:717-722`).

Word times on a transcript change when:

- `AlignExportCensorCues` CAS-updates `video_transcripts.cues` for flagged untimed cues (`censor_alignment.go:117`).
- Deadzone trim replaces cue JSON for a time range (`internal/deadzone/apply.go:361-401`). That drops cues inside the zone via `ClipCueJSON`. It does not edit a single word's start and end. It also writes `text`, `search`, `coverage`, and clears `raw` (`deadzone_queries.sql:94-102`), then `NotifyVideoTranscript` (`apply.go:399`). The video file is not rewritten. Speaker, face, and visual sample deletes continue after `trimTranscripts` (`apply.go:404` onward); each statement was not re-listed.

`ImportCaptions` (`editor.go:953`) can add captions from a source. Whether those captions arrive with transcript word times was not re-read.

Caption presets: `POST /api/stitch/projects/:id/captions/save-preset` inserts `caption_presets(created_by, name, style)` (`caption_preview.go:316`). That is style JSON, not word times.

## Thumbnail editor

Routes: `cmd/web/handlers/api/thumbnail_api/thumbnail.go:39-63`, mounted at `/stitch` (`server.go:772`).

Stored spec: `stitch_thumbnails.spec` jsonb. Migration `00150_stitch_thumbnails.sql` defines `stitch_thumbnails`, `stitch_thumbnail_renders`, `thumb_history`, `thumb_styles`, and `stitch_projects.thumbnail_id`. The migration file was not re-opened in this pass; the live SQL is `thumbnail_queries.sql`.

Layer edits call `Service.Mutate` (`service.go:599-662`), used by `AddLayer` (`service.go:899`), reorder (`1028`), delete (`1051`), style (`1126`), move (`1539`), crop (`1757`), layout (`1906`). `Mutate`:

- Appends `thumb_history` with `spec_before` / `spec_after` (`service.go:649`).
- `UpdateStitchThumbnail` (`thumbnail_queries.sql:22-26`, called `service.go:652`): `spec`, `rev=rev+1`, `status='draft'`, `asset_id=NULL`, `width/height/bytes/error` cleared.

`GET /stitch/thumbnails/:tid/preview.jpg` (`thumbnail.go:1461-1488`) calls `Runtime.Preview` or `PreviewVariant` and returns JPEG with `Cache-Control: private, no-store`. `Preview` renders the stored spec and returns bytes (`runtime.go:145-161`). `PreviewVariant` comment (`runtime.go:241-244`): scales a copy of stored geometry and never writes the thumbnail back.

`POST .../render` → `Service.Render` (`service.go:773-855`):

- `renderer.Render` produces JPEG.
- Rejects empty, non-JPEG, or ≥ 2_000_000 bytes (`service.go:798-804`).
- `AddThumbnailAsset` stores the JPEG (`service.go:810`). Asset table is the stitch asset store used by thumbnails (`stitch_assets` via `StitchAssetWriter` in `NewRuntime`, `runtime.go:131`). The insert statement inside `AddThumbnailAsset` was not re-opened.
- Transaction: `MarkThumbnailRendered` sets `status='rendered'` and `asset_id` (`thumbnail_queries.sql:48-50`, `service.go:837`).
- `RecordThumbnailRender` inserts `stitch_thumbnail_renders` (`service.go:844`).
- `AppendThumbnailHistory` action `render` (`service.go:847`).

Faces the web runtime reads:

- `NewRuntime` wires `Faces: authorizedFrames{db}` (`runtime.go:107-114`). It does not wire `vision.FaceProvider`.
- `authorizedFrames.Faces` (`runtime.go:414-420`): "Faces reads the stored face index. It does not call a detector." It calls `poster.LoadFacesNear`.
- `LoadFacesNear` (`internal/poster/store.go:200-221`) and SQL `hand_internal_poster_store.sql:51-72`: `face_observations` joined to `face_index_sets` where the set is `active`, `status='succeeded'`, the face is not dismissed, and the sample is the nearest within 2.5 seconds.
- `authorizedFrames.SubjectMask` returns an error and does not call a segmenter (`runtime.go:423-425`). A subject mask used by the painter is a stored PNG when one exists. The bobble/mask file read was not re-opened; the web provider's own `SubjectMask` does not segment live video.
- Frame pixels come from `Grab` → JPEG decode (`runtime.go:405-411`).

`RepairSafeZone` comment says it requires current, source-fingerprint-matched face observations (`internal/thumbs/editor.go:246-248`). The implementation then requires `renderer.faceProvider()` and `Frames` (`editor.go:268`) and continues into `Mutate`. On the web runtime, `faceProvider().Faces` is the stored index above, not a live detector and not a separate fingerprint query. The comment and the web provider disagree. The rest of `RepairSafeZone` after line 268 was not re-read.

`set project thumbnail` (`POST /stitch/projects/:id/thumbnail`) writes `stitch_projects.thumbnail_id`. The update statement was not re-opened.

## Show notes and show workspace

Show notes edit rundown text and scene JSON. They do not rewrite media files or transcript word times on the paths below.

Yjs room: `GET /api/show-notes/:id/document/:room` (`server.go:670`, server constructed `server.go:134`). Client provider is `static/js/show-workspace.js` (websocket URL `/api/show-notes/${noteID}/document`). The JS file was not re-opened this pass; the route and persistence were.

`PostgresPersistence.StoreUpdateContext` (`internal/shownote/collaboration.go:80-150`) in one transaction:

- Locks `show_note_documents` (`LockShowNoteDocument`, line 99).
- Appends the Yjs update to `show_note_document_updates` (`AppendShowNoteDocumentUpdate`, lines 124-127; SQL `show_note_workspace_queries.sql:65-67`).
- Projects markdown onto `show_note_documents.markdown` and `revision` (`CommitShowNoteDocumentUpdateProjection`, lines 129-132; SQL lines 69-72).
- `replaceReferenceProjection` (`collaboration.go:134`, function at `252`) upserts `show_note_references` (`UpsertShowNoteReference` at `collaboration.go:317`, SQL `show_note_workspace_queries.sql:157-169`) from `ParseMarkdown`. It links video, clip, and marker ids when those rows exist. It does not update `video_transcripts`.
- Inserts `show_note_room_events` type `document_revision` (`collaboration.go:138-142`).
- `TouchShowNote` (`collaboration.go:144`).

`HandleSetScene` (`cmd/web/handlers/api/shownote_api/live.go:125-146`) writes the raw JSON body to `show_notes.scene_state` via `SetShowNoteScene` and broadcasts it. The producer renders locally; this is the persistence path (`live.go:125-128`).

`POST /api/show-notes/:id/references/:referenceId/materialize` is registered (`server.go:677`). Whether that handler inserts a `clips` row was not line-traced. Do not treat materialize as a transcript edit.

`PUT /api/show-notes/:id` updates note title, description, and live flag (`shownote_api/note.go:15-17`). Columns beyond that comment were not re-read.

## Mutation index

| Mutation | File:line | Tables / columns |
|---|---|---|
| Stitch `Commit` document | `internal/stitch/store.go:674-686` | `stitch_edits` insert; `stitch_projects.document`, `revision`, `undo_stack`, `redo_stack`, `title` |
| Alignment job on `request_alignment` | `store.go:620`; SQL `hand_internal_stitch_store.sql:37-38` | `stitch_alignment_jobs` |
| Retry failed alignment | `store.go:631`; SQL line 45-46 | same row status `pending`, `result` cleared |
| Caption words from aligner | `alignment_apply.go:162`; group `alignment_group.go:160` | `stitch_projects.document` captions via `Commit`; job status via `AlignmentApplyApplyAlignmentResultOnce6` |
| Group job `SourceWords` | `alignment_group.go:182` | `stitch_alignment_jobs.result` |
| Censor timing job insert | `censor_word_timing.go:49-59` | `stitch_alignment_jobs` caption `censor-word-timing` |
| Censor timing job finish | `alignment_worker.go:122-128` | job status/result only |
| Transcript cue CAS | `censor_alignment.go:117`; SQL `hand_internal_stitch_censor_alignment.sql:6` | `video_transcripts.cues` |
| Censor audio file | `editor_censor_audio.go:74-76` | filesystem only |
| Censor settings | `editor.go:662` → `operations` `set_settings` → `Commit` | `document.settings.censor` |
| Manual bleep | `editor.go:505` → `operations.go:1029` | `document.censor_marks` |
| Caption text/span | `editor.go:605` → `operations.go:660-692` | `document.captions`; word times cleared when text or span changes |
| Undo / redo | `store.go:1002` | new `stitch_projects.document` revision |
| Editor enable / legacy migrate | `stitch.go:504`; SQL `hand_internal_stitch_store.sql:22` | `stitch_projects.document`, `document_version`, `editor_enabled` |
| Clip save | `clip_api/update.go:124`; `clip_queries.sql:33-46` | `clips.start_ts`, `end_ts`, `duration`, `title`, `description`, `color`, `filter_stack` |
| Clip create | `video_api/clips_create.go:97`; `clip_queries.sql:10-31` | `clips` insert without filter or crops |
| Clip crops | `clip_queries.sql:48-52` | `clips.crops` |
| Shot list | `shot_list.go:49`; `clip_queries.sql:60-64` | `clips.shot_list` |
| Silence snap toggle | `cut-page.js:528-529` | `localStorage` only |
| Thumbnail spec edit | `thumbs/service.go:649-652`; `thumbnail_queries.sql:22-26` | `thumb_history`; `stitch_thumbnails.spec`, `rev`, `status=draft`, `asset_id` null |
| Thumbnail render | `thumbs/service.go:810-847` | stitch asset JPEG, `stitch_thumbnails` rendered columns, `stitch_thumbnail_renders`, `thumb_history` |
| Thumbnail preview.jpg | `thumbnail.go:1487-1488`; `runtime.go:145-161,241-244` | no spec write |
| Caption preset | `caption_preview.go:316` | `caption_presets` |
| Show note Yjs | `collaboration.go:124-144` | `show_note_document_updates`, `show_note_documents.markdown`, `show_note_references`, `show_note_room_events`, `show_notes` touch |
| Scene | `shownote_api/live.go:141` | `show_notes.scene_state` |
| Deadzone trim | `deadzone/apply.go:392`; `deadzone_queries.sql:94-102` | `video_transcripts.text`, `search`, `cues`, `coverage`, `raw` |
| MCP snap silence | `mcp/stitch_editor.go:183` | same `Commit` document as the editor |

## What was not verified

- `ImportCaptions` word-time copy from the source transcript.
- `HandleCopyProject`, `editorYouTube`, and stitch export-enqueue SQL (export encode is out of scope).
- The exact `AddThumbnailAsset` insert column list and `POST /stitch/projects/:id/thumbnail` update of `stitch_projects.thumbnail_id`.
- `RepairSafeZone` after `editor.go:268` (whether it calls `Mutate`, and whether any non-web face provider checks a source fingerprint).
- `replaceReferenceProjection` delete of stale `show_note_references` rows after the upsert loop.
- `HandleMaterializeReference` and whether it inserts `clips`.
- `HandleUpdateShowNote` column list beyond the file comment.
- Deadzone actions other than transcript trim (speaker, face, and visual deletes exist after `apply.go:404`; each SQL name was not listed).
- Whether the cut-page export censor panel changes the live `<video>` mute state.
- `Store.historyMove` stack-pointer assignment after `store.go:1097`.
- Picture-look application inside the export encoder. Live preview does not apply it as a CSS filter.
- Generated `*_gen.go` / `*_templ.go` were treated as build output of the SQL and templates cited beside them, not as a second source of behavior.
