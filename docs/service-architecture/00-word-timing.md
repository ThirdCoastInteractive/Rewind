# Source word timing

Rewind records speech text, media coverage and individual word intervals separately. A transcript can cover the entire episode and still lack the time of a particular word. A successful transcription or a nonempty word array alone cannot establish that a specific occurrence is usable.

```mermaid
flowchart LR
  Import[Sidecar import] --> Stored[Source cues and available word times]
  Recognition[Whisper transcription] --> Stored
  Stored --> Check[Check closed source for timing gaps]
  Check -->|Gap found| Job[ml_jobs align_words]
  Repair[Requested passage repair] --> Job
  Job --> Worker[Leased ML worker]
  Worker --> Model[Alignment service]
  Model -->|Verified intervals| Stored
  Stored --> Preview[Stitch preview]
  Stored --> Export[Stitch export]
```

## Preserve the source

- [Caption ingestion](../../internal/ingest/captions.go) stores cue text and available WebVTT word intervals. The [parser](../../pkg/captions/parse.go) recognizes rolling display echoes. A multi-word fragment has no internal boundaries. The loader can recover timing from a preserved source sidecar when it reproduces the exact cleaned player file. Automatic tracks use the separate language suffix on import.
- [Whisper parsing](../../pkg/captions/whisper_json.go) keeps segment text even when recognition returns only a partial word list. The transcript range writer preserves that distinction when merging slices. Missing speech text requires recognition or correction. Timing repair alone cannot restore it.
- [Arrival](../../internal/ingest/jobs.go), [caption catch-up](../../internal/ingest/catchup.go) and [completed transcription](../../cmd/ml/transcribe.go) check for gaps. A new primary imported during catch-up keeps a pending check if it is held or enqueueing fails. A global ML pause defers worker claims. No archive-wide repair follows automatically from deploying the code.

## Repair existing text

Before publishing a new Whisper slice, the worker checks for missing timing evidence. It groups nearby gaps and reruns recognition with fresh decoder context on whole cues, including up to two neighbors on each side. The extra work is limited to eight reads and the smaller of four minutes or 30% of the slice. A replacement must pass the passage safety checks, retain at least two thirds of the words by count and clear every timing gap in the passage. A failed check leaves the first pass intact.

For a saved cue with a partial word list, a rejected placement can trigger two measurements of the surrounding phrase with 150 ms and 500 ms of padding. The worker inserts only missing flagged words with unambiguous token positions and agreeing measurements. It preserves cue text, cue boundaries and valid word times. Two identical unconfirmed-word failures with no progress on the retry stop for source review. Service failures retain their separate retry budget.

[QueueMissingWordTimes](../../internal/transcription/align_job.go) checks the selected track. [CueNeedsAlignment](../../pkg/censor/readiness.go) targets spoken cues with no valid word time and flagged occurrences with no ordered valid match. Some ordinary untimed tokens can remain in a partially timed cue. Playback and export check plausible but misplaced intervals separately.

The [ML worker](../../cmd/ml/align_words.go) uses the [gap repair path](../../internal/wordalign/gaps.go). It checks the active lease and original transcript before publication. A partial success saves verified intervals with the original backup and advances the job fingerprint where possible. Remaining gaps can retry within the existing budget. Explicitly restarting a stopped job resets its failure counters. Automatic intake respects stopped work.

Use `inspect_transcript_word_timings` for track evidence and `repair_transcript_words` with a video ID for a gap report. A dry run of `align_transcript_words` lists the selected source ranges only. To request an actual repair, use `dry_run:false` and bound the passage in source seconds. Verify the resulting words after the job finishes.

## Preview and export

Masked spellings use the censor catalog’s spoken equivalent for measurement when the same policy flags both forms. The private timing copy preserves the caption wording. If a short caption has reversed word times, the verifier can read the entire phrase with extra audio on each side. Both reads must agree on every word in order, with an independent timed neighbor and no conflicting nearby occurrence. A missing token or a low-confidence placement fails this check. The cache reuses verified measurements and revisits unresolved entries when a new verification method ships.

For unprompted English speech checks, a missing occurrence on one crop can trigger a third independent crop. Conflicting positions or duplicate candidates remain unresolved. A longer alignment requires an additional measured neighbor in each crop.

The [timeline](../../internal/stitch/timeline.go) matches each source once and maps occurrences through cut boundaries and playback speed. [Source timing](../../internal/stitch/measured_timing.go) checks flagged words against the recording, including words with plausible native timestamps. Preview queues missing measurements and export waits for them. Both read the same [cache](../../internal/wordalign/measurement_cache.go). The transcript and saved project stay unchanged.

As soon as a censored export enters the queue, the [web worker](../../internal/encode/queued_timing.go) can begin checking the source cues used by that cut. It reads the frozen timeline and censor settings, grouping repeated uses of each recording. Editor and stopped-export checks take priority over this work. The `export.timing.warm` trace records the job, revision, source count and how many sources still need measurements. The in-memory queue is bounded. A restart or full queue leaves the remaining checks to preflight. Rendering still requires confirmed source words and each output placement still needs its own audio check.

For a timed match, Rewind aligns the phrase with 120 ms and 500 ms of context. Both placements must identify the same token, score at least 0.45, agree within 100 ms on each edge, stay inside the cue and preserve word order. Rewind uses the earlier start and later end before applying the project pad. If the windows disagree, Rewind retries with neighboring phrases when available.

For disputed words, [phrase recovery](../../internal/wordalign/phrase.go) measures up to five words with 40 ms and 280 ms of context. It requires a unique target and a corroborating timed neighbor. The measurement cache keeps confirmed placements and retries older unresolved words once when the new recovery method becomes available.

For remaining English disputes, the [speech service](../../services/alignment/recover.py) reads two cuts of a ten-second source excerpt with local Parakeet. It searches within 1.5 seconds of the disputed onset. A repeated candidate in that range is ambiguous. Both reads must identify the same occurrence with an adjacent transcript word. Punctuation emitted during a pause does not extend a spoken word. The aligner tries the following phrase and then a phrase that includes preceding words. If the mixed audio cannot be confirmed and the optional Conv-TasNet weights are present, the service can separate the voices in up to three cuts. Each accepted cut must have only one matching occurrence across both voices. Two independent cuts must agree. Separation is used only to locate the word. The mute affects the original mix.

The two forced alignments must overlap, agree within 100 ms on each edge and each score at least 0.45. Ordinarily a word must overlap its caption, stay within 250 ms of its edges and preserve word order. A larger shift requires matching surrounding words in both reads. A full two-word caption or a small ordered shift at a sentence edge can qualify with one matching neighbor. A displaced word must come within 600 ms of the caption and cannot extend more than a second beyond it. When a speaker change interrupts a phrase, the two cuts can use different alignment contexts if each yields exactly one valid measurement and both recognize the same two preceding words. A reversed timestamp can be discounted for an adjacent unconfirmed word whose position both reads confirm. If an overlapping line starts before its caption, both independently separated cuts must also agree on the exact three-word prefix before Rewind can discount the unconfirmed times of those three words. Confirmed neighbors remain protected. A competing occurrence in an overlapping neighboring caption blocks speech recovery. The original transcript and the project's configured padding stay unchanged.

An unresolved word with a usable native time keeps its original mute and appears in `unconfirmed_words`. A word absent from both the text and the word list cannot be identified by forced alignment.

Export accepts usable intervals up to three seconds. A flagged occurrence without a usable word interval blocks rendering. An inconclusive source check alone does not block an export with a usable interval. The rendered mute can still miss speech if the original word time was wrong. For an eligible closed Whisper source, [Stitch export](05-export-publish.md) can request a bounded passage repair, release the encoder slot and check the current export again. A missing transcript still fails a censored export. Repairing the source does not change existing media files.

Each failed placement retains its source, export time, caption bounds, hit index under the frozen lexicon, caption fingerprint and transcript version. A timing-only patch must preserve measured anchors and the order of retained words. Overlapping speech is allowed. The worker uses the larger passage for recognition and checks individual disputed words on short excerpts. The second pair of short reads can distinguish repeated tokens with unique context on both sides. For overlapping dialogue, the verifier can isolate three voices locally. It requires one candidate per excerpt, matching speech context and independent acoustic measurements within 100 ms on both edges. It never substitutes a timestamp from the caption alone.

[Dependency resolution](../../cmd/ml/held_timing.go) rechecks each held export under its own settings and project revision. A bounded additional passage is eligible after progress. If any occurrence remains unresolved, the event and censor result report the remaining source times and reasons. The export can resume after fresh measurements satisfy every dispute, subject to the existing attempt limit and review holds. A completed passage alone cannot release it. The final render preflight and audio checks still run. In ClickStack, follow `export.timing.warm`, `export.timing.repair`, `export.timing.resolve` and `export.timing.catchup` by job ID.

## Checking a completed Stitch export

Use `check_export_censor` on the finished export. Set `verify_audio` to true to decode the file again and inspect `live_audio_verification`. This read-only check uses the frozen export settings and marks. It leaves the stored report and upload eligibility unchanged. The report lists automatic `spans`, source confirmation in `source_measured`, hand-placed `manual_spans` and missing placements in `unaligned_words`. Unconfirmed and unaligned entries include the source and export times in seconds. A manual mark never supplies a missing word time.

For silence and tone, the [audio verifier](../../pkg/censor/verify.go) decodes the final audio and checks both channels inside each interval, allowing a margin for codec artifacts. `audio_verification.failures` identifies the export seconds and channel (1 or 2). A signal failure gives `failed`. Missing checks, missing word times or incomplete coverage give `incomplete`. Pitch shifts and replacement clips report `unchecked` for the signal check. A passing signal check alone cannot establish transcript completeness. Rewind requests a fresh render when an older censored export lacks current verification evidence.

For a stereo AAC MP4 with complete timing and failed signal checks, the encoder [retries the failed intervals](../../internal/encode/censor_repair.go) once on the final mix. It copies the video stream, checks stream layout, duration and sync, and verifies all intervals on both channels. It swaps in the candidate only if the checks pass and the worker still owns the export. The original failure report remains in `before_audio_repair`.
