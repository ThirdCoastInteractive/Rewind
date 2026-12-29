# Verify the sound of a cut

Use Rewind MCP. Start with `get_clipping_workflow` or `get_shortform_workflow` for the known source, creator or channel. Check the requested censor treatment against the show guide. An audit leaves edits, review state and analysis jobs alone. For a strictly read-only request, listen to existing samples and renders only. Skip new previews, cancellations and saved observations. List any unheard passages.

## Build a listening queue

1. Read `get_stitch_project` for the requested cut, review notes and status. Inspect an existing editor document with `stitch_inspect`. Record the revision, resolved tracks, split audio ranges, transitions, gain, ducking, censor settings and manual marks. A first inspect can import legacy data. For strict read-only work use available metadata and existing renders if an import would be needed.
2. Include the first and last line, teaser exit, every new join, both ends of removals, fades, music entries, end card and each reported issue. Check embedded playback, secondary tracks and repeated occurrences of the same line. Prioritize reported misses and edits near speech.
3. Compare retained source ranges with `get_transcript` and `inspect_transcript_word_timings`. Check the actual language, word boundaries, low-confidence words and absent timings. An episode-wide warning may concern discarded material. A timed cue can still lack the target word. If available to an administrator, `inspect_censor_lexicon` helps explain matches. Check project-specific allowances and additions too.
4. Use `get_edit_context` with `expected_revision` and the affected project time in `at_us`. Set `options.skip_frame` to true for timing alone. Inspect the audible lane of a split edit, both sides of a transition and each occurrence of a repeated line.

## Listen in batches

Queue `get_review_audio_batch` with `project_id`, `expected_revision`, `operation_key` and optional `job_id` for an attached project to gather samples around joins and censor marks. Poll `get_project_preview` with the returned `task_id` and project ID until completion. Request the next page with a new key and `offset` set to `next_offset` if `has_more`. For an authorized cancellation of your obsolete preview, use `cancel_project_preview` with `project_id`, `task_id`, `expected_revision` and a new key.

Compare the returned events with the listening queue. Cover missing or reported ranges with `stitch_audio_preview` using `project_id`, explicit `revision`, `start_us` and `end_us` in windows of up to four seconds. Each preview renders a mixed WAV. Play it with available audio support while the signed URL is valid. Keep signed links out of notes and reports. If playback is unavailable or preview permissions are missing, mark the range unheard and give the reviewer its timestamp. When asked to save evidence, use `record_validation_evidence` with `project_id`, `expected_revision`, `reason` and a new `operation_key`. In `options` give `category:rendered_audio`, `status:reviewed` or `status:concern` and the project range in `start_us` and `end_us`.

Listen for a surviving consonant, a lost neighboring word, an audible duplicate on another lane, an abrupt change of ambience, music covering speech, or a laugh cut off by the next line. Note the exact audible failure. A waveform, transcript, silent picture or successful preview request alone cannot establish the result.

## Repair only when requested

- For a single local miss, preserve the project mode and other settings. Use `stitch_apply` with `upsert_censor_mark` in project microseconds. Cover the audible word with enough margin for its edges. Check whether the current mode produces silence or a tone. Avoid changing the entire project's sound to solve one mark.
- For a bad join, move the cut to a natural gap or adjust the sound boundary. Check any displaced marks, captions and chapters using [rewind-longform](../../rewind-longform/SKILL.md). Follow [rewind-clip](../SKILL.md) for revision checks and review locks.
- For missing word times, `align_transcript_words` with `dry_run:true` only plans work. When authorized, limit repair to affected sources or project, run with `dry_run:false`, follow `get_ml_job` and recheck timing. Alignment cannot supply missing transcript text.
- Reopen the saved revision, regenerate the affected windows and listen again. Old previews describe the old mix. Keep unresolved rows open if a change cannot be heard.

## Separate the project from the file

For a specified export, use `get_stitch_export` and `check_export_censor` with its export ID. Compare rendered revision, mode, padding, failed words, span timebase and status. Treat pending, unknown, incomplete or mismatched evidence as unresolved. Do not guess the clock of unknown spans. Verify the actual file at the relevant times when accessible. A new project preview cannot establish what an older file contains.

Report project or export ID, revision, number of events checked versus queued, distinct windows actually heard and any untested areas. Group clean samples, then list each exception with project time, source time, lane, audible symptom, change and retest result. Distinguish sampled audio from continuous listening. Route concerns about meaning or visible text to [rewind-youtube-review](../../rewind-youtube-review/SKILL.md).
