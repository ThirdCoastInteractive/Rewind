# ML processing audit

This guide covers the job kinds in the `ml_jobs` constraint and the word-timing paths.

Canonical kinds (13), constraint `ml_jobs_kind_check` in `internal/db/sql/migrations/00223_library_image_gen.sql:70-74`:

`transcribe`, `refine_boundaries`, `context_windows`, `visual_index`, `face_index`, `comment_classify`, `speech_tone`, `diarize`, `audio_events`, `clip_judgment`, `voice_match`, `align_words`, `image_gen`.

`align_words` was added in `00218`. `image_gen` is the only kind allowed a NULL `video_id` (`00223:76-86`, partial unique index `ml_jobs_image_gen_identity`).

Plugin constants in `pkg/plugin/plugin.go:109-122` cover every kind except `face_index` and `image_gen`. Those two are raw strings: `face_index` at the enqueue sites, `image_gen` as `internal/imagegen/imagegen.go:43`. `KindEmbed` is the string `visual_index`. `KindAlignWords` is documented as timestamping existing cue text, not a new ASR pass (`plugin.go:121-122`).

`repair_transcript` is a boolean column on a `transcribe` row, not a kind. `asr-replace` is a prompt version on `transcribe` (`internal/transcription/device.go:22-24`, `ReplacePromptVersion = "asr-replace"`). Censor word timing is a `stitch_alignment_jobs` row, not an `ml_jobs` row.

Word start/end times live inside `video_transcripts.cues` JSON (`captions.Cue.Words`), written by `UpsertVideoTranscript` (`cmd/ml/captions.go:89`). There is no separate word-time column. `WordValid` (`pkg/censor/align.go:233-245`) accepts a word only when start and end are finite, ordered, and shorter than `WordMaxDur` (3 seconds, `align.go:227`). The cue window is not a second clock.

## Plain answer: who writes word start/end

| Path | Writes source `video_transcripts.cues[].words` start/end? |
|---|---|
| `transcribe` / whisper.cpp DTW | **Yes.** First pass. |
| `repair_transcript` (same kind, flag set) | **Yes.** Re-runs whisper on a range and offsets word times. |
| `asr-replace` (same kind, prompt version) | **Yes.** Replaces the transcript, including new whisper word times. |
| `align_words` | **Yes.** Second pass. WhisperX forced alignment. Keeps cue text. |
| stitch `censor-word-timing` | **Yes**, but only cues that still have an untimed flagged word inside the cut. Not an `ml_jobs` kind. |
| regular stitch caption alignment | **No** on the source transcript. **Yes** on the stitch project's caption words. |
| `diarize`, `voice_match`, `speech_tone`, `audio_events`, `context_windows`, `refine_boundaries`, `clip_judgment`, `visual_index`, `face_index`, `comment_classify`, `image_gen` | **No.** |

`handleTranscribe` does not call `InsertAlignWords`, `AlignVideoWordGaps`, or `QueueCensorWordTiming`. A grep of `cmd/ml/transcribe.go` for those names is empty. After a successful caption pass it enqueues context, diarize, audio events, and speech tone (`transcribe.go:239-253`) and stops.

## 1. Mermaid

SQL claim gate is `rewind_ml_dependencies_ready`. The live body is the **Up** of `internal/db/sql/migrations/00200_context_does_not_wait_on_voice_match.sql:6-53`. No later migration replaces that function (the next definitions are older: 00198, 00197, 00178, 00156). The Down in the same file is not live. Claim queries call it (`internal/db/sql/queries/ml_job_queries.sql:74` and the peer query). `ml.paused` also blocks claims (`ml_job_queries.sql:75-78`).

```mermaid
flowchart TD
  subgraph free["No SQL wait (ELSE branch, 00200:16)"]
    transcribe
    align_words
    visual_index
    face_index
    comment_classify
    speech_tone
    audio_events
    image_gen
    diarize
  end

  diarize -->|"speaker_turns with source_fingerprint (00200:37-38)"| voice_match
  transcribe --> context_windows
  audio_events --> context_windows
  diarize --> context_windows
  transcribe --> refine_boundaries
  diarize --> refine_boundaries
  voice_match --> refine_boundaries
  context_windows --> refine_boundaries
  transcribe --> clip_judgment
  diarize --> clip_judgment
  voice_match --> clip_judgment
  context_windows --> clip_judgment
  refine_boundaries --> clip_judgment
```

Solid arrows are the `required` arrays in `00200:10-16`. Extra stored-result gates, same function:

- `voice_match` also needs `speaker_turns.source_fingerprint <> ''` (`00200:37-38`).
- `context_windows`, `refine_boundaries`, and `clip_judgment` need `video_transcripts.analysis_ready` (`00200:46-47`).
- If `diarize.model` is `nemotron-3`, those three also need speaker turns (`00200:41-42`).
- `context_windows` needs a succeeded `audio_event_sets` row unless `audio_events.model` is `off` (`00200:43-45`).
- An open upstream job does not block when the stored result already exists: `analysis_ready`, succeeded `audio_event_sets`, or `speaker_turns` (`00200:23-28`).
- Waits on `audio_events` / `diarize` / `voice_match` are skipped when the runtime setting is `off` (`00200:19-20`).

Enqueue edges that are **not** the claim gate (the worker inserts the next row itself):

```mermaid
flowchart LR
  transcribe -->|"239-253, does not enqueue align_words"| context_windows
  transcribe --> diarize
  transcribe --> audio_events
  transcribe --> speech_tone
  diarize -->|"588-592"| context_windows
  diarize --> voice_match
  audio_events -->|"291"| context_windows
  context_windows -->|"466-470 priority 50"| refine_boundaries
  refine_boundaries -->|"123"| clip_judgment
```

`align_words` is queued later, by export hold, MCP, or the word-timing backfill. It is not a child of transcribe.

## Process: rewind-ml

Entry is `cmd/ml/main.go`. After DB open, runtime config, and `modelruntime.Serve` (`main.go:103`), startup requeues orphaned processing rows (`main.go:110`), then:

- `LISTEN` channel `ml_jobs` (`main.go:128`, `db.RunListenLoop`).
- maintenance every minute (`runMLMaintenance`, `main.go:129` and `:237-286`).
- lease recovery, GPU-used loop, topic backfill (`main.go:130-132`).
- sidecars, in this order (`main.go:137-145`): Ollama, vision, textcls, diarize, audio events, alignment, imagegen, whisper pool, voice campaigns.
- one queue dispatcher per kind from `mlWorkerKindGroups`. Each dispatcher receives queue notifications and runs eligible jobs on different videos concurrently, up to the live `ml.concurrent` setting. Kinds that share GPU admission have one slot each.

`mlWorkerKindGroups` (`main.go:417-439`) starts one group each for: `transcribe`, `align_words`, `context_windows`, `refine_boundaries`, `diarize`, `clip_judgment`, `comment_classify`, `speech_tone`, `audio_events`, `voice_match`, `face_index`, `image_gen`. **`visual_index` is not in the list.** `ML_SKIP_KINDS` can drop groups (`filterSkippedKindGroups`, `main.go:147`).

`gpuAdmission` is a package mutex (`cmd/ml/worker.go:32-34`). `kindUsesGPU` (`worker.go:581-589`) is true only for `visual_index`, `face_index`, `context_windows`, `clip_judgment`, and `image_gen`. The comment says transcribe and diarize stay off the lock for every device, including cuda. `withGPUAdmission` (`worker.go:592-598`) locks only those kinds. `claimSlotLimit` caps a single GPU kind at 1 (`worker.go:575-577`).

Claim is `ClaimMLJob` inside the worker loop. The handler switch is `processMLJob` (`worker.go:252-333`):

| Kind | Handler |
|---|---|
| `transcribe` | `handleTranscribe` `cmd/ml/transcribe.go:32` |
| `align_words` | `handleAlignWords` `cmd/ml/align_words.go:12` |
| `face_index` | `handleFaceVision` `cmd/ml/vision.go:164` |
| `context_windows` | `handleContextWindows` `cmd/ml/context.go:38` |
| `refine_boundaries` | `handleRefineBoundaries` `cmd/ml/refine.go:20` |
| `comment_classify` | `handleCommentClassify` `cmd/ml/textcls.go:132` |
| `speech_tone` | `handleSpeechTone` `cmd/ml/textcls.go:139` |
| `diarize` | `handleDiarize` `cmd/ml/diarize.go:367` |
| `voice_match` | `handleVoiceMatch` `cmd/ml/voice_match.go:61` |
| `audio_events` | `handleAudioEvents` `cmd/ml/audio_events.go:157` |
| `clip_judgment` | `handleClipJudgment` `cmd/ml/clip_judgment.go:45` |
| `image_gen` | `handleImageGen` `cmd/ml/imagegen_job.go:19` |
| `visual_index` | short-circuit `err = nil` at `worker.go:289-291`. Does not call `handleVision`. Does not take the GPU lock. |
| anything else | `unknown ml job kind` at `worker.go:332` |

`mlJobSkipsOllama` (`worker.go:204`) is true for every kind except `transcribe`. Transcribe is the kind that takes `modelruntime.Acquire`.

Maintenance (`runMLMaintenance` in `cmd/ml/main.go`) retries `episode.ready`, reconciles missing captions, promotes recent archive jobs, recovers waiting context and enqueues selected face indexes. Enabling `ml.catchup` also backfills audio events, speech tone, speaker analysis and clip judgment.

Every minute the archive audit rotates through up to 128 closed masters, checks up to 12 candidates in detail and schedules at most four repairs. It covers recent files and recordings with prior chapter work, clips or explicit requests. `ml.catchup` extends the audit to the rest of the library. Rewind uses saved Whisper coverage to resume gaps, backs up severely collapsed imported YouTube tracks before transcription, and checks speaker, sound and chapter coverage. A final ranged caption pass can refresh chapters even if the old windows stretched across the new ending. Cancelled and paused work stays stopped. The queue limits audit-generated transcription and chapter work to 24 pending jobs per kind, with a stable identity for each repair. Check the `ml.archive.audit` span and its `archive.repair.queued` events in ClickStack.

The documented enqueue door is `plugin.Enqueue` / `EnqueueID` (`pkg/plugin/plugin.go:125-129`). OSS `LocalML` (`pkg/plugin/builtin/ml.go:19-129`) writes `ml_jobs`. Full-file `transcribe` whose prompt is not `asr-replace` reuses an existing full job or calls `EnqueueIfIncomplete` (`ml.go:54-74`). Ranged or request-key transcribe uses `EnqueueTranscription` (`ml.go:76-103`). Everything else uses `EnqueueMLJob` (`ml.go:105-116`). Many callers still insert through `db.Queries` directly.

When a passage repair changes the transcript of a closed recording, `CoalesceRepairChapters` supersedes pending unguided retries for older transcript fingerprints. If chapters already exist, the worker waits 90 seconds after the latest correction before refreshing them. Existing chapters stay available. Live passes, guided retries and first generation have no added delay. Check `ml_jobs.retry_at` for the pending refresh. A chapter response with truncated output or invalid cue references gets one split retry with separate evidence for each half. Look for `context.chunk.split` in ClickStack.

### Sidecars and ports

`defaultRuntimeDir` is `/runtime` (`cmd/ml/runtime.go:22`). A non-local URL skips the in-process start and uses the configured host.

| Service | Default URL | Port in code | Start command | Models |
|---|---|---|---|---|
| Vision | `VISION_URL` `http://127.0.0.1:3003` (`main.go:369`) | `--port 3003` (`main.go:379`) | `$RUNTIME_DIR/vision/bin/python -m uvicorn app:app --host 0.0.0.0 --port 3003 --workers 1`, cwd `VISION_APP_DIR` default `/opt/vision`. Fallback `python3` or `uvicorn` (`main.go:380-387`). | `VISION_MODEL_DIR` default `/models/vision` (`services/vision/models.py:42`). Go constants: CLIP `ViT-B-32__openai`, face `antelopev2` (`internal/vision/client.go:24-27`). |
| Textcls | `TEXTCLS_URL` `http://127.0.0.1:3004` (`main.go:483`, `:494`) | `--port 3004` (`main.go:504`) | same uvicorn pattern, cwd `TEXTCLS_APP_DIR` default `/opt/textcls`. | `TEXTCLS_MODEL_DIR` default `/models/textcls` (`services/textcls/models.py:38`). |
| Diarize | `DIARIZE_URL` `http://127.0.0.1:3005` (`cmd/ml/diarize.go:145`, `:200`) | `--port 3005` (`diarize.go:215`) | `$RUNTIME_DIR/diarize/bin/python -m uvicorn app:app --host 0.0.0.0 --port 3005 --workers 1`, cwd `DIARIZE_APP_DIR` default `/opt/diarize`. | `DIARIZE_MODEL_DIR` default `/models/diarize` (`services/diarize/models.py:27`). |
| Audio events | `AUDIO_EVENTS_URL` `http://127.0.0.1:3006` | `audioEventsPort = "3006"` (`cmd/ml/audio_events_runtime.go:20`, args at `:105`) | uvicorn `app:app` on 3006, cwd `AUDIO_EVENTS_APP_DIR` default `/opt/audio_events`. | `AUDIO_EVENTS_MODEL_DIR` default `/models/audio_events`, model `yamnet` (`services/audio_events/models.py:10-16`). |
| Alignment | starter default `http://127.0.0.1:3007` (`cmd/ml/alignment_runtime.go:18`). Client default if `ALIGNMENT_URL` is empty: `http://rewind-ml:3007` (`internal/alignment/client.go:68-73`). | **not** a Go `--port`. Python `ALIGNMENT_PORT` default `3007`, bind `ALIGNMENT_BIND` default `0.0.0.0` (`services/alignment/app.py:158-162`). | `$RUNTIME_DIR/alignment/bin/python /opt/alignment/app.py serve` (`alignment_runtime.go:36-38`). `ensureAlignment` may pip-install from `ALIGNMENT_LOCK` default `/opt/alignment/requirements.txt` (`alignment_runtime.go:55-56`). | `ALIGNMENT_MODEL_DIR` default `/models/alignment`. `whisperx.load_align_model`, device hard-coded `cpu` (`services/alignment/app.py:31-39`). Scratch `ALIGNMENT_SCRATCH_DIR` default `/runtime/alignment` (`app.py:96`). |
| Imagegen | `IMAGEGEN_URL` `http://127.0.0.1:3008` (`cmd/ml/imagegen_runtime.go:22`) | Python `IMAGEGEN_PORT` default `3008` (`services/imagegen/app.py:17`). Go does not pass `--port`. | `$RUNTIME_DIR/imagegen/bin/python /opt/imagegen/app.py` (`imagegen_runtime.go:27-39`). Boot does **not** pip-install and does **not** download weights. A missing venv logs and returns. | Stamp `IMAGEGEN_STAMP` default `/models/imagegen/installed.json` (`internal/imagegen/imagegen.go:79-82`, `services/imagegen/app.py:18`). Model id `ByteDance/SDXL-Lightning` (`imagegen.go:23`). |
| Ollama | `OLLAMA_HOST` default `http://127.0.0.1:11434` (`main.go:293`) | that URL | `ollama serve` (`main.go:333`). `OLLAMA_NUM_PARALLEL` is 1 from `main.go:136`. Worker does not pull models (`main.go:357`). | blob directory is not hardcoded past `OLLAMA_HOST`. |
| Whisper | not a sidecar port | in-process pool (`startWhisperPool`, `main.go:144`) or `whisper-cli` | GGML file under `WHISPER_MODEL_DIR` default `/models/whisper`, model default `large-v3-turbo` (`cmd/ml/whisper.go:30-31`, `:69`). | |

HTTP routes confirmed in the service files:

- Vision: `POST /v1/models/manage`, `GET /v1/capabilities`, `POST /v1/subject-mask`, `POST /v1/predict-batch`, `POST /v1/runtime/release` (`services/vision/app.py`). No `@app.get("/health")` in that file.
- Textcls: `GET /health` (`services/textcls/app.py:87`), `GET /v1/models`, `POST /v1/models/manage`, `POST /v1/classify`.
- Diarize: `GET /health` (`services/diarize/app.py:168`), `GET /v1/models`, `GET /v1/voice-model`, `POST /v1/models/manage`, `POST /v1/diarize`, `POST /v1/voice-embeddings`. Voice match uses these voice routes. There is no seventh voice port.
- Audio events: `GET /health` (`services/audio_events/app.py:50`), `GET /v1/models`, `GET /v1/capabilities`, `POST /v1/models/manage`, `POST /v1/audio-events`.
- The [alignment service](../../services/alignment/app.py) exposes `GET /health`, `POST /align` for supplied text and `POST /recover-word` for [bounded verification of a disputed English word](../../services/alignment/recover.py). The last endpoint returns paired timing measurements when the local speech model and both alignments corroborate the word.
- Imagegen: `GET /health`, `POST /generate` (`services/imagegen/app.py:43-51`). Refuses `image`, `frame_id`, and `init_image` (`app.py:62-64`).

### Alignment client

`internal/alignment/client.go`:

- `FromEnv` (`:68-73`) reads `ALIGNMENT_URL`, else `http://rewind-ml:3007`.
- `health` (`:134-160`) is `GET {URL}/health` and requires JSON `{"state":"ready"}`.
- `alignRequest` (`:335-347`) is `POST {URL}/align` with JSON `audio_path`, `text`, `language`, `start`, `end`, `context_pad`.
- Response (`:85-94`): `state`, `error`, `words[{text, start, end, score}]`.
- Python states from `align_payload` (`services/alignment/app.py:17-68`): `valid`, `partial_unalignable`, `unalignable`, `unsupported_language`, `missing_model`, `error`. Successful word times are source-time seconds (`ws+start`, `app.py:57`).
- `align_source_payload` (`app.py:70`) extracts a padded wav with ffmpeg and refuses paths outside `DOWNLOADS_DIR`.

Callers of `Client.Align`:

- `internal/wordalign/cues.go` `AlignCues` (called from `AlignVideoWordGaps`, `gaps.go:65-69`). This is the `align_words` job and the shared source-transcript writer.
- Stitch caption alignment (`internal/stitch/alignment_runtime.go:89`) for ordinary captions. That result is applied to the **project** caption, not `video_transcripts`.
- The censor stitch job does not call `client.Align` in `alignment_runtime.go`. It calls `RunCensorWordTimingJob` (`alignment_runtime.go:41-44`), which aligns through the store and writes source cues. That path still uses `alignment.FromEnv` inside `AlignExportCensorCues`.

## 2. One subsection per kind

### transcribe

- **Enqueue.** `plugin.Transcribe` from `pkg/archive/archive.go:66`. Ingest: `internal/ingest/whisper.go:108` and `:199-201` (`enqueueCaptionReplace` / `EnqueueCaptions`). `internal/clipready/store.go:70-72`. Live slices: `internal/download/live_slices.go:54` and `:217` (`plugin.EnqueueID`, request key `live:N`, priority 5). Coverage: `internal/transcription/job_coverage.go:200` via `LocalML`. MCP: `internal/mcp/transcription.go:168`. Workflows map the captions action to `plugin.KindTranscribe` (`cmd/web/handlers/api/video_api/workflows.go:183`).
- **Handler.** `handleTranscribe` `cmd/ml/transcribe.go:32`. Switch arm `worker.go:295-296`.
- **Reads.** `videos` row and `videos.video_path` via `resolveVideoPath` (`transcribe.go:33-50`). Open downloads hold a full-file pass (`transcribe.go:55-60`). Existing transcript coverage can skip whisper unless the prompt is `asr-replace`.
- **Writes.** Whisper full JSON is parsed by `captions.ParseWhisperJSON` (`transcribe.go:548-571`) and stored with `ingestTranscriptFile` → `UpsertVideoTranscript` (`captions.go:24`, `:89`; `finishFullCaptionPass` at `transcribe.go:574-589`). A `.vtt` is written beside the JSON (`transcribe.go:564-570`). Ranged slices go through `transcription.StoreSlice` / `StoreRange`, which keep the cue, including `Words`. Follow-on inserts: context, diarize, audio events, speech tone (`transcribe.go:239-253`).
- **Input bytes.** The video file (or the HTTP download path), converted to a 16 kHz wav (`whisper.go:304-312`). Not a DB bytea column.
- **Dependencies.** SQL: empty (`00200` ELSE). Go: whisper CLI must support `-ojf` (`whisper.go:127-131`) and a DTW preset (`whisper.go:260-264`). `generateCaptionsWithWhisperConfig` forces `JSONOutput = true` (`whisper.go:336`) and passes `-dtw` when the binary advertises it (`whisper.go:192`, pool `whisper_pool.go:319-320`).
- **Word times.** The first Whisper pass supplies the stored word intervals. The parser uses neighboring spoken DTW points to correct a misplaced interval. At a caption boundary it can use the one adjacent word when the points are within half a second. Playback and rendering apply the project's censor padding.

### repair_transcript (not a kind)

- **Enqueue.** Same kind `transcribe`, `RepairTranscript: true`. Web retry: `cmd/web/handlers/api/video_api/generation_retry.go:89` (`EnqueueGenerationRetry`, prompt `repair-v1:<uuid>`, range up to 3600 seconds). MCP: `internal/mcp/analysis_reset.go:199` area, same flag.
- **Handler.** `handleTranscribe` delegates at `transcribe.go:52-53` to `handleTranscriptRepair` `cmd/ml/transcript_repair.go:20`.
- **Reads.** Existing `video_transcripts` and the video file. Re-runs whisper in chunks over `range_start`/`range_end`.
- **Writes.** `offsetRepairCue` (`transcript_repair.go:141-148`) adds the range start to cue start/end **and** to every `cue.Words[i].Start` / `End`. Then backup plus replace of transcript text and cues. Follow-on: context retry and `maybeEnqueueDiarize`.
- **Word times.** When a rerun would drop flagged speech, the worker retains the saved text and can update word times within a unique matching phrase of three or more words at the same location. The job reports `repair_result: timing_only` and the number of changed words. Both the normal replacement and this timing update use the same Whisper pass, backup and publication transaction.
- A repair can also resolve a repeated flagged utterance when Whisper hears both a non-speech event and the single surviving utterance. The worker checks the two adjacent saved cues together and separately on their original audio before opening the publication transaction. It replaces only the corroborated sound cue and preserves the surviving word times and all neighboring cues. The job reports `confirmed_non_speech` and the source bounds of the sound caption.

### asr-replace (not a kind)

- **Enqueue.** Prompt version `transcription.ReplacePromptVersion` (`device.go:22-24`). `LocalML` does not collapse this into the ordinary full-file reuse path (`ml.go:54`). Ingest `enqueueCaptionReplace` (`internal/ingest/whisper.go:100-111`) and `EnqueueCaptions` (`whisper.go:166`) plus `plugin.Requeue`. MCP transcription also queues a replace.
- **Handler.** Ordinary `handleTranscribe`. The prompt keeps an explicit rerun, so a finished transcript is replaced.
- **Word times: YES.** New whisper DTW words replace the stored cues.

### align_words

- **Enqueue.** `transcription.InsertAlignWords` (`internal/transcription/align_job.go:18-46`) calls `EnqueueAlignWords`. SQL hardcodes kind `align_words`, model digest `whisperx-source-v1`, prompt `align-words-v1` (`internal/db/sql/queries/align_words.sql:1-14`). Input hash is `gaps` or `range:%.3f:%.3f`. Priority 40. Callers of `InsertAlignWords`: export hold `internal/encode/censor_hold.go:118` when the range still has gaps; MCP `internal/mcp/align_words.go:58` and `:165`. Backfill `QueueWordTimingBackfill` (`internal/transcription/backfill.go:41` and `:160-166`) enqueues `KindAlignWords` the same way. Backfill callers: `cmd/web/handlers/admin/transcription_backfill.go:53` and `internal/mcp/transcript_repair.go:67`.
- **Handler.** `handleAlignWords` `cmd/ml/align_words.go:12`, which calls `wordalign.AlignVideoWordGaps` at `:25`.
- **Reads.** Transcript via `wordalign.Load` (`gaps.go:42`). Selects cue indexes with `censor.CueNeedsAlignment` (`gaps.go:54-60`). If none, returns 0 and writes nothing (`gaps.go:62-63`). Audio file goes to the alignment sidecar.
- **Writes.** `SameText` refuses a text change (`gaps.go:72-74`). Optional `BackupTranscriptRepair` (`gaps.go:86-89`). Then `CensorAlignmentAlignExportCensorCues` compare-and-swaps `video_transcripts.cues` (`gaps.go:92-98`). On success, `ResumeStitchExportsForJob` (`align_words.go:40`).
- **Dependencies.** SQL: empty. Go: `alignment.FromEnv().WaitReady` (`gaps.go:65-68`).
- **Word times: YES.** Text-preserving second pass. `AlignCues` (`internal/wordalign/cues.go:152-160`) does not replace a cue that already has a valid word; it only patches flagged tokens (`salvageFlaggedPatches`). A cue with no valid word gets a full word-time replacement.
- **Caveat.** `EnqueueAlignWords` requeues on conflict only when status is `error` or `cancelled` (`align_words.sql:12`). Live `ml_jobs_status_check` (`internal/db/sql/migrations/00072_ml_jobs_cancelled.sql:3-5`) has `failed`, not `error`. A `failed` row is not flipped back to `queued` by this CASE. `cancelled` is.

### context_windows

- **Enqueue.** `enqueueEnrichedContext` (`cmd/ml/analysis_enqueue.go:23` and the insert at `:79`, priority 100, prompt `mlcore.PromptVersion`, input hash = timeline fingerprint). Also `internal/contextwindow` `Enqueue` / `EnqueuePrefix` / `EnqueueRetry` / coverage enqueue (`validate.go:67`, `:130`; `prefix.go:148`; `enqueue_coverage.go:107`). Web context retry uses `contextwindow.EnqueueRetry` (`generation_retry.go:75`). Called after transcribe, diarize, and audio events.
- **Go gate before insert.** `enqueueEnrichedContext` refuses until the transcript has speech, the transcript is finished when duration is known, and (when those models are enabled) speaker turns and a succeeded audio-event set are already stored. It does not enqueue under a voice-campaign scope. It marks clip judgments stale first.
- **Handler.** `handleContextWindows` `cmd/ml/context.go:38`. Before the handler, the worker may release an unfinished context and calls `admitContextOrYield` (`worker.go:301-308`). The handler itself may call `maybeEnqueueAudioEvents`.
- **Reads.** Video, transcript fingerprint and cues, speaker turns, audio events. The [speaker index](../../internal/analysistimeline/speakers.go) uses the union of a voice's turns. Attribution requires a single voice covering at least half the interval. When ordered word times account for the full caption, the index groups words by speaker and marks disputed words as uncertain. Context and clip judgment preserve the original cue IDs and use recording-local speaker labels. Neither stage edits the transcript.
- **Agent transcript.** `get_transcript` retains the original cue text and words. The optional `speaker_spans` field gives the start, end, text, speaker ID and reliable name for each group. Unknown speakers have blank IDs, and matched voices without a reliable name keep a blank person field. `reliable_speakers=true` keeps only complete cues with a reliable name. A speaker-filtered `search_transcripts` query checks attributed passages and retains the surrounding conversation for review.
- **Writes.** `UpdateContextWindowSet` (`context.go:457-460`). `insertGeneratedWindow` (`context.go:581`) returns `*db.ContextWindow` (the SQL body of that function was not opened). Topic binds after commit (`context.go:475-478`). Inside the same transaction it enqueues `refine_boundaries` at priority 50 (`context.go:466-470`).
- **Dependencies.** SQL required: `transcribe`, `audio_events`, `diarize` (`00200:13`), plus `analysis_ready`, the nemotron speaker-turn gate, and a succeeded audio-event set unless audio events are off. **Not** `voice_match`. Migration 00200 removed that wait.
- **GPU.** Takes `gpuAdmission` even though the model call is Ollama (`worker.go:583`).
- **Word times: NO.**

### refine_boundaries

- **Enqueue.** Automatic, from context success (`context.go:466-470`). Analysis reset can requeue the kind (`internal/analysisreset/reset.go:46`).
- **Handler.** `handleRefineBoundaries` `cmd/ml/refine.go:20`.
- **Reads.** Context-window shorts, transcript cues, speaker turns, audio events, waveform peaks file `<video dir>/waveform/peaks.i16`.
- **Writes.** `UpdateRefinedShortBounds` on the short's start/end and boundary quality/reason (`refine.go:112`). Then `enqueueClipJudgment` (`refine.go:123`).
- **Dependencies.** SQL required: `transcribe`, `diarize`, `voice_match`, `context_windows` (`00200:14`), plus `analysis_ready` and the nemotron speaker-turn gate.
- **GPU.** Not in `kindUsesGPU`. CPU. Does not call a sidecar.
- **Word times: NO.**

### clip_judgment

- **Enqueue.** `enqueueClipJudgment` after refine (`cmd/ml/clip_judgment.go:358`, called at `refine.go:123`). Backfill `enqueueClipJudgmentBackfill` (`clip_judgment.go:413`) from maintenance when `ml.catchup` (`main.go:266`). Also `internal/ingest/jobs.go:785-790` via `plugin.Enqueue`.
- **Handler.** `handleClipJudgment` `cmd/ml/clip_judgment.go:45`. Provider is `clip_judgment.provider` (`off`, `ollama`, or `jev`). `off` returns success without scoring. Worker also runs `releaseStaleClipJudgment` and `admitContextOrYield` (`worker.go:321-328`).
- **Reads.** Transcript fingerprint, analysis-timeline cues, context windows.
- **Writes.** `UpsertClipJudgmentCheckpoint` (`clip_judgment.go:304`) into the context-window analysis (features, judgments, rank).
- **Dependencies.** SQL required: `transcribe`, `diarize`, `voice_match`, `context_windows`, `refine_boundaries` (`00200:15`), plus `analysis_ready` and the nemotron speaker-turn gate.
- **GPU.** Takes `gpuAdmission` (`worker.go:583`).
- **Word times: NO.**

### diarize

The [window stitcher](../../services/diarize/inference.py) keeps temporary speaker labels through the recording. The [final pass](../../services/diarize/segments.py) uses solo speech and per-window separation to apply the 20-label output limit. If several temporary voices share one output label, those turns carry `pooled: true`. They mask crosstalk in other voices� samples and stay out of identity matches, named transcript spans and speaker reels. Stored turns change only when reanalyzed.

[Speaker attribution](../../internal/analysistimeline/speakers.go) checks ordered word intervals against the turns. A passage can include different speakers. The transcript exposes speaker spans where the words support them and leaves ambiguous labels blank. Analysis uses recording-local labels because named matches may arrive later.

- **Enqueue.** `internal/diarize/enqueue.go` (`EnqueueIfMissing` / `EnqueueOnDemand` / `EnqueueAgain`, plugin job at `:260` and `:287`). `maybeEnqueueDiarize` (`cmd/ml/diarize.go:309`) after transcribe (`transcribe.go:246`) and from maintenance backfill (`main.go:262`). `EnqueueCaptions` also calls `EnqueueIfMissing`. Workflows map speakers to this kind (`workflows.go:187`). Analysis reset requeues it (`reset.go:126`).
- **Handler.** `handleDiarize` `cmd/ml/diarize.go:367`. A disabled diarize model returns success without work.
- **Reads.** `videos.video_path`, media fingerprint, deadzone regions. Sidecar `POST /v1/diarize` on a cached 16 kHz wav.
- **Writes.** `UpsertSpeakerTurns` (`diarize.go:571`). Then `enqueueEnrichedContext` (`:588`) and `queueVoiceMatch` (`:591`).
- **Dependencies.** SQL required array is empty (`00200:11`). Downstream jobs wait on this kind and on stored turns. Go returns `waiting_model` when the sidecar or model is missing.
- **GPU.** Explicitly off `gpuAdmission` (`worker.go:586-588`).
- **Word times: NO.** Turn start/end are speaker turns, not transcript words.

### voice_match

[Voice samples](../../services/diarize/voice_embeddings.py) exclude competing speakers and pooled tracks. The v3 recipe normalizes speech to 0.05 RMS. For tracks with at least a minute of solo intervals it takes up to 12 distributed samples. An hour or more of solo speech raises the cap to 36. Each retained sample must agree with the other retained samples. Both sample count and speech duration must retain a majority. Where sufficient audio survives, two disjoint groups of alternating samples must agree on the same speaker.

The [standard decision](../../internal/voicematch/support.go) requires 0.85 cosine similarity and a 0.10 lead, with two supporting references if available. [Cross-recording consensus](../../internal/voicematch/consensus.go) can accept a raw winner with a lead of at least 0.04 when two separate recordings score at least 0.90, both sample groups score at least 0.92 with a lead of 0.02, and the centered comparison confirms the same winner at 0.75 with a 0.20 lead. This rule requires a raw score of at least 0.97, or 0.95 for a host in the show's cast. Centering requires ten profiles and gives each equal weight. The [review tiebreaker](../../internal/voicematch/review_rank.go) never promotes a runner-up to an automatic identity.

`enroll_voiceprint` accepts optional `sample_spans` in source seconds for an existing enabled profile and an exact manual identity. Use 3-8 seconds of solo speech per interval, at least 30 seconds in total, sorted and disjoint, with up to 16 intervals. A dry run validates the intervals. The worker checks that 30 seconds survive silence and outlier removal. Curated references replace whole-track evidence on that recording. Two independent curated recordings supersede all whole-track evidence for the person. A winner with curated evidence also needs ten samples, strong agreement across both groups, two supporting recordings and a raw score of at least 0.94.

The worker refreshes current eligible references in small batches under `voice-match-v3-references`. These jobs preserve existing labels, proposals and automatic assignments. Matching excludes the target recording, copies with the same file hash and embeddings produced with another recipe. Manual names and rejected candidates remain protected.

- **Enqueue.** `queueVoiceMatch` (`cmd/ml/voice_match.go:23-31`) after a diarize write. Skipped when the context is a voice-campaign scope or there is no eligible profile. Also voice campaigns (`cmd/ml/voice_campaign.go`). Analysis reset requeues it.
- **Handler.** `handleVoiceMatch` `cmd/ml/voice_match.go:61`. Model string in the worker is `resemblyzer` (`worker.go:263-264`). CPU. Calls the diarize sidecar `POST /v1/voice-embeddings`, not its own port.
- **Reads.** `speaker_turns`, voice enrollment targets, video wav.
- **Writes.** `publishVoiceEmbeddings` calls `voicematch.Process` (`internal/voicematch/voicematch.go:266`). That writes `ReplaceVoiceReferenceEmbeddings` (`:339`), `UpsertSpeakerMatchProposal` (`:474`), and `UpsertVoiceAutoMatch` (`:488`). `voiceprint_db.go:218` is a separate enrollment/profile upsert of the same auto-match query. The voiceprint comment says this path does not update `video_speaker_identities`.
- **Dependencies.** SQL required: `diarize` (`00200:12`), and `speaker_turns` with a non-empty `source_fingerprint` (`00200:37-38`). The open-job check also matches `input_hash` to `source_fingerprint || ':' || turn_hash` (`00200:22`).
- **Word times: NO.**

### audio_events

- **Enqueue.** `internal/audioevents/enqueue.go` (`plugin.KindAudioEvents` at `:163`, `:194`, `:206`). `maybeEnqueueAudioEvents` (`cmd/ml/audio_events.go:32`) after transcribe (`transcribe.go:249`) and at the start of context handling. Maintenance backfill when `ml.catchup` and `audio_events.backfill` (`main.go:253-256`). Voice campaigns can enqueue it too. Workflows map the sound action here (`workflows.go:189`).
- **Handler.** `handleAudioEvents` `cmd/ml/audio_events.go:157`.
- **Reads.** Video file, fingerprint, deadzones. Sidecar `POST /v1/audio-events` (YAMNet).
- **Writes.** `UpsertAudioEventSet` (`audio_events.go:273`) and `InsertMediaEvent` (`:284`) after `DeleteMediaEventsForSet` (`:280`). Then `enqueueEnrichedContext` (`:291`).
- **Dependencies.** SQL: empty. When the model setting is `off`, other jobs do not wait on it.
- **Word times: NO.**

### speech_tone

- **Enqueue.** `enqueueSpeechToneForVideo` (`cmd/ml/textcls.go:39`, plugin enqueue at `:82` and `:122`) after transcribe (`transcribe.go:253`). Maintenance `enqueueTextcls` when `ml.catchup` (`main.go:259`). MCP `runEnqueueOSINTJob` → `enqueueOSINTMLJob` (`internal/mcp/osint.go:1046-1052`) with kind `speech_tone`.
- **Handler.** `handleSpeechTone` `cmd/ml/textcls.go:139`.
- **Reads.** Transcript cues or context windows. `POST /v1/classify` on the textcls sidecar.
- **Writes.** `textcls.UpsertSpeechScore` (`textcls.go:219`, store `internal/textcls/store.go:186`).
- **Dependencies.** SQL: empty. Go yields while the transcript is unfinished (`speechToneTranscriptReadiness`).
- **Word times: NO.**

### comment_classify

- **Enqueue.** `internal/textcls/enqueue.go:9-12` `EnqueueCommentClassifyJob` returns nil and does not insert. Comment ingest calls that no-op. MCP `enqueue_comment_classify` does insert, through `enqueueOSINTMLJob` (`osint.go:1046-1052`) and `plugin.Enqueue` with kind `comment_classify`. `plugin.Classify` exists. A test inserts the kind directly (`internal/integration/ml_retry_test.go:216`).
- **Handler.** `handleCommentClassify` `cmd/ml/textcls.go:132-137`. If textcls is up, it returns nil. It does not read comments and does not write scores.
- **Writes.** None on the success path. `UpsertCommentScore` exists in `internal/textcls/store.go` and was not found as a production caller of this handler.
- **Dependencies.** SQL: empty.
- **Word times: NO.**

### face_index

- **Enqueue.** Maintenance `enqueueSelectedFaceIndexes` (`cmd/ml/vision.go:62`, called `main.go:250`). Direct insert at `vision.go:112`: kind `face_index`, priority 500, prompt `samples-5s-v1`, transcript hash = media fingerprint, model digest = face model fingerprint. Also `internal/vision/selection.go:73` `EnqueueMLJob` plus `RequeueMLJob` at `:77`.
- **Handler.** `handleFaceVision` `cmd/ml/vision.go:164` → `vision.IndexFaceJob` (`internal/vision/face_index.go:23`).
- **Sampling.** The worker compares adjacent one-second seek thumbnails to find scene changes. It decodes a full video frame at the midpoint of each shot outside manual skip ranges. When several midpoints fall in the same 30-second window, the longest shot wins. Without a usable fine seek sheet, the worker samples the midpoint of each minute of usable video. The existing five-second grid is the checkpoint unit, so a partially completed scan can resume where it left off.
- **Writes.** The `antelopev2` detector receives up to 32 selected frames per batch. The worker stores each observed face and its JPEG preview at the decoded frame timestamp. Detection rows and scan progress commit together. Eligible observations enter grouping when `vision.face_grouping` is enabled.
- **Dependencies.** SQL: empty (ELSE).
- **GPU.** Takes `gpuAdmission`.
- **Word times: NO.**

### visual_index

- **Kind exists** in the check constraint and as `plugin.KindEmbed`.
- **Enqueue helpers** `internal/vision/enqueue.go:62` and `:98` build a `visual_index` job (prompt `samples-5s-v1`, CLIP model). `enqueueVision` is defined at `cmd/ml/vision.go:36`. `runMLMaintenance` does not call it.
- **Worker.** Omitted from `mlWorkerKindGroups` (`main.go:421-434`). If a row were claimed, `processMLJob` sets `err = nil` and does not call `handleVision` (`worker.go:289-291`). Comment: "Visual index does not start and does not take the GPU lock."
- **Would-have-written,** if `IndexJob` were wired: `visual_index_sets` and `visual_frame_embeddings`. That function is not on the claim path.
- **Dependencies.** SQL: empty.
- **Word times: NO.**

### image_gen

- **Enqueue.** `imagegen.Enqueue` (`internal/imagegen/imagegen.go:200-214`) inserts kind `image_gen`, prompt `sdxl-lightning-4step-v1`, priority 200. Callers: `cmd/web/handlers/api/thumbnail_api/library_http.go:269` and `internal/mcp/library_tools.go:111`.
- **Handler.** `handleImageGen` `cmd/ml/imagegen_job.go:19`.
- **Reads.** The job checkpoint as `imagegen.Request`. No video file. `video_id` may be null.
- **Writes.** `publishImageGen` (`imagegen_job.go:97`) stores a library plate or clipart (PNG under the exports dir) and records `library_version_id` on the checkpoint. Sidecar `POST /generate`.
- **Dependencies.** SQL: empty. Sidecar must already have weights; boot will not download them.
- **GPU.** Takes `gpuAdmission` (`worker.go:583-587`).
- **Word times: NO.**

### censor-word-timing (not an ml_jobs kind)

- **Enqueue.** `QueueCensorWordTiming` (`internal/stitch/censor_word_timing.go:30-65`) inserts `stitch_alignment_jobs` with `caption_id` `censor-word-timing`, `model_version` `censor-word-timing-v1`, status `pending`, then `NOTIFY stitch_alignment_jobs_changed`. Callers: stitch preview `cmd/web/handlers/api/stitch_api/live_preview.go:137` and export `internal/encode/stitch.go:1307` (`ensureExportCensorWordTiming`).
- **Worker.** Not a rewind-ml kind worker. `internal/stitch/alignment_runtime.go` `StartAlignmentWorker` (`:15`). `pkg/rewindapp/run.go` role `alignment` starts it. When `CaptionID == CensorWordTimingCaption` (`alignment_runtime.go:41-44`) it calls `RunCensorWordTimingJob` (`censor_word_timing.go:70`).
- **Reads.** Project censor settings and the source transcript. `selectCensorAlignmentCues` (`internal/stitch/censor_evidence.go:23-47`) skips cues outside the cut (plus 1.25 seconds) and skips cues where `cueHasUntimedFlaggedWord` is false (`censor_evidence.go:50-59`). A cue whose `censor_alignment` receipt already matches `wordalign.CueEvidence` is also skipped. The comment at `censor_evidence.go:10-12` and `:35-37` says rewriting already-timed swears moves the bleep and changes the transcript fingerprint, which supersedes context windows.
- **Writes.** Source `video_transcripts.cues` through the censor alignment CAS (`AlignExportCensorCues`). Same WhisperX sidecar (`alignment.FromEnv`), not whisper.cpp.
- **Word times: YES**, only for flagged words that are still untimed inside the cut. Timed swears are not resent.

### regular stitch caption alignment (not source word timing)

- **Worker.** Same `StartAlignmentWorker`. Any other caption id calls `client.Align` (`alignment_runtime.go:89`) and `ApplyAlignmentResult` (`alignment_runtime.go:103`).
- **Writes.** Caption word times on the stitch project document, mapped from source microseconds into segment time. Does not update `video_transcripts.cues`.
- **Word times on the source transcript: NO.** Word times on the project caption: YES.

## 3. Why word timing is still a second pass

Whisper already stores per-word start and end. `generateCaptionsWithWhisperConfig` refuses to run without a DTW preset (`cmd/ml/whisper.go:260-264`), requires `-ojf` (`whisper.go:127-131`), forces JSON output (`whisper.go:336`), and the CUDA pool also passes `-dtw` (`cmd/ml/whisper_pool.go:319-320`). `finishFullCaptionPass` (`cmd/ml/transcribe.go:574-589`) ingests that JSON, words included. `handleTranscribe` then enqueues context, diarize, audio events, and speech tone. It never calls `InsertAlignWords`.

The second pass exists because censor and export do not treat those whisper times as final for flagged tokens, and because many cues have no usable word array (VTT or imports, missing start/end, or a span `WordValid` rejects at 3 seconds). It is a different model: WhisperX forced alignment on port 3007 (`services/alignment/app.py:1` and `:39`), job identity `whisperx-source-v1` / `align-words-v1`. It is required to keep the cue text (`SameText` in `gaps.go:72`).

Four functions the product owner named:

1. **`CueNeedsAlignment`** (`pkg/censor/readiness.go:76-95`). Silence and blank cues return false. If any flagged token is not `Aligned`, it returns true. If any stored word is `WordValid`, it returns false. Otherwise speech with no valid word time returns true. A cue whose flagged tokens are already timed is not realigned, even when some other token has no time (`readiness.go:74-75`).

2. **`AlignVideoWordGaps`** (`internal/wordalign/gaps.go:29-103`). Marks only cues `CueNeedsAlignment` accepts (`gaps.go:58`). Zero marks means a successful no-op (`gaps.go:62-63`). Otherwise it calls the sidecar and CAS-updates `video_transcripts.cues`. `AlignCues` (`internal/wordalign/cues.go:152-160`) still refuses to replace a cue that already has one valid word; it patches flagged tokens only.

3. **`QueueCensorWordTiming`** (`internal/stitch/censor_word_timing.go:30`). This is the preview/export queue. It does not insert `ml_jobs`. The worker's selector is stricter than `CueNeedsAlignment`: `cueHasUntimedFlaggedWord` (`internal/stitch/censor_evidence.go:50-59`) sends a cue only when a swear has no usable stored time. A spoken cue with no flags is not sent, even if it has no word times.

4. **`InsertAlignWords`** (`internal/transcription/align_job.go:18`). This is the `ml_jobs` queue for the same sidecar. Callers are the export hold (`internal/encode/censor_hold.go:118`), MCP `align_transcript_words` (`internal/mcp/align_words.go:58`), and the word-timing backfill (`internal/transcription/backfill.go:160`). Transcribe is not a caller.

The backfill predicate is a third test and does not match the other two. `HasMissingWordTiming` (`backfill.go:245-266`) is true when any nonempty spoken cue lacks `cueHasTimedWord`. That helper (`backfill.go:272-283`) accepts any token with `end > start` within 0.5 seconds of the cue and does **not** apply `WordMaxDur`. A cue with one long word can look finished to the backfill and still fail `WordValid` / `CueNeedsAlignment` for a flagged token.

`repair_transcript` and `asr-replace` are not this second pass. They run whisper.cpp again and replace cue text as well as times.

## 4. Unverified

- The SQL inside `insertGeneratedWindow` (`cmd/ml/context.go:581`) was not opened. The signature returns `*db.ContextWindow`, and `UpdateContextWindowSet` at `context.go:457` was read. Column-level claims beyond that were not made.
- `cmd/ml/context_recover.go` was not read end to end. Maintenance does call `recoverWaitingContext` (`main.go:273`).
- Production `docker-compose.yml` was not re-checked for `ALIGNMENT_URL` or `TEXTCLS_URL`. The Go defaults above are what the process uses when the env vars are empty.
- Ollama's on-disk blob directory is not named in the starter. Only `OLLAMA_HOST` (`main.go:293`) and `ollama serve` (`main.go:333`) were confirmed.
- Callers of `internal/vision/enqueue.go` `EnqueueFingerprint` / `EnqueueAgain` were not exhaustively listed. Maintenance does not call `enqueueVision`. The worker will not run a `visual_index` row.
- `UpsertCommentScore` was not traced past the store. The claim handler does not call it.
- Wiki pages named in `Agents.md` were not fetched. This report follows the code.
- No database was queried. Whether production rows exist for `visual_index` or stub `comment_classify` jobs is unknown.
- The `EnqueueAlignWords` status mismatch (`error` vs live `failed`) is a code fact, not a measured production failure. It is in the `align_words` section above.
