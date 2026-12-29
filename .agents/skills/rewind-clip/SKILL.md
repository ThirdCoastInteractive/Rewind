---
name: rewind-clip
description: Start or resume a Rewind clipping assignment, find a spoken exchange, select candidates, coordinate deliverables or assemble an edit in Stitch. Use rewind-shortform for portrait edits and rewind-timeline-and-calendar for chronological research or scheduling.
---

# Cut or revise a Rewind project

Work through Rewind MCP. Call `get_clipping_workflow` for landscape work or `get_shortform_workflow` for portrait work with the known `video_id`, `creator_id` or `channel_id`. If you started without a source, call again once it is known. Use `refresh:true` if unchanged page bodies are missing from context. Read the current guide and show format for the opening, recurring segments and break cues. If unavailable, state what is missing and rely on source evidence.

Confirm the authorized shows and any exclusions before sourcing new footage, including discoveries on YouTube. Ask before expanding a restricted list. When parallel editing is requested, give each editor a format or distinct source ranges. Track feedback and publication separately. Check for prior cuts across assignments before reserving more footage.

## Coordinate the assignment

For research, planning or an audit, stay read-only. Resolve the full episode by date, title, runtime and playable source. Compare `list_clipping_jobs` and `list_stitch_projects` by video before creating anything. Check `get_approved_examples`. Follow explicit creative instructions, then the job's saved preferences. For a new assignment check `get_clipping_profile`. Use the show format and skill defaults to fill gaps. Keep human review, permissions and publication protections intact. For additional lore use `wiki_list` in the clipping tree and read only matching active pages.

For an authorized assignment only, follow these steps.

1. Resume the matching `get_clipping_job`, or use `create_clipping_job` with `video_ids`, title, requested `formats`, instructions and temporary preference `values`. Attach verified existing `project_ids` when starting or with `update_clipping_job`. Compare the saved snapshot before an authorized `refresh_profile` using `preview:true`.
2. Read `get_clipping_job_tasks`. Use `claim_clipping_task` with job, task and current task revision. Respect other holders. Call `checkpoint_clipping_task` before the lease expires and after saves. Include source discoveries, candidate and project IDs, saved revisions, verification and next steps. On interruption, reread the checkpoint and saved work before reclaiming an available task. Only `complete_clipping_task` when the corresponding evidence is saved.
3. For each editorial write use a unique `operation_key`. Reuse it only for an identical retry. For other tools use the fields in their schemas. Use the latest revision of the object being changed. Refresh on conflicts. Pause or block the job with a clear reason when needed.

## Start at the user's requested stage

- **Cut a whole episode or extend a short edit.** Use [rewind-longform](../rewind-longform/SKILL.md) to compare finished projects, follow complete stories and preserve existing timing. Use [episode coverage](../rewind-longform/references/episode-coverage.md) to account for omissions and repeated footage.
- **Review a cut.** Use [rewind-youtube-review](../rewind-youtube-review/SKILL.md) for speech, on-screen text, packaging and rights concerns. Use [audio review](references/audio-review.md) for listening checks across joins and censor marks. A review request alone leaves the edit and submission state unchanged. For a strictly read-only audit, use existing evidence and renders. Skip new previews, saved observations, legacy imports and batch or validation calls that append check history.
- **Find moments.** Resolve the recording with `search_library` and `get_video`. Check `list_flagged_moments` for viewer marks or `find_clip_candidates` for spoken lines. Return source links, ranges and the reason each moment works. A search alone needs no saved clips.
- **Make a cut.** Compare `list_editorial_candidates` with existing edits. Use `save_clip_candidates` with title, format, source ranges and evidence including premise, hook, payoff, callbacks, flags, context IDs, subjects, frame suggestions, concerns and reason. Check overlaps. Use `get_editorial_candidate` and `update_editorial_candidate` with one complete entry to refine boundaries or mark it selected or rejected. Assemble selected work with `create_project_from_candidate`. Respect existing-work and overlap stops.
- **Revise.** Start with `get_stitch_project` and the latest `review_feedback`, then `stitch_inspect`. A review timestamp is on the project clock. Resolve its segment, trim and speed before inspecting the source. Preserve unrelated edits, locks and human decisions.

## Choose boundaries from evidence

Read `list_skip_sections` for each source. Use `get_context_windows` to locate the subject and a bounded `get_transcript` to read the exchange. Check `get_video_frames` when a visual explains the reaction. Include the question, watched material, last reply and any tag that changes the meaning. Preserve a cold open or a joke over returning music. For a real interruption, keep the two useful ranges next to each other. Record episode-wide exclusions only when requested, using `skip_section` with source seconds and `trim:false`.

Candidate ranges use `video_id` and integer microseconds from `start_us` inclusive to `end_us` exclusive. Transcript tools may use seconds. Pass `expected_revision` and `at_us` to `get_edit_context` to resolve project times. Check the operation schema before mixing clocks. Use the candidate's `expected_revision` when updating it or assembling the selected cut. Switch to the project's own revision for subsequent edits.

## Edit and verify

Use `stitch_apply` with the inspected revision, operation key and a meaningful summary. Preview uncertain edits with `dry_run`. Reuse a key only for an identical retry. On a conflict, inspect again and reconcile the changed section. Look up effects with `stitch_effect_catalog`. Put compilation music on its own lane and duck it under speech.

For a missed bleep, check the censor mode and audible lane. Administrators can also check `inspect_censor_lexicon`. Compare source text with `inspect_transcript_word_timings`. A cue can have some timed words and still miss the relevant one. `align_transcript_words` in dry-run mode lists ranges only. When repair is requested, target the affected source seconds or project with `dry_run:false`, follow `get_ml_job` and recheck the words. Alignment cannot restore missing speech text. Confirm against the audio before considering a bounded transcription redo.

Use [titles and covers](references/titles-and-covers.md) to write a hook, render the cover and verify the saved selection.

For a local bleep correction, use `upsert_censor_mark` in `stitch_apply` with project `start_us` and `end_us`. Check the changed frame with `stitch_frame`. For sound, pass the saved revision and up to four seconds to `stitch_audio_preview` and listen to the returned audio. For a rendered file, `check_export_censor` reports stored evidence only. An incomplete result may leave speech audible. Report that limitation and listen at the affected time before claiming a fix.

Run `validate_stitch_project` on the saved project and `validate_clipping_job` when there is an assignment. Follow [rewind-review](../rewind-review/SKILL.md) for batch preparation, returned edits, feedback and completion. Report links, runtimes, verification and any uncertainty. Export or publish only as requested.

Consult the [tool finder](references/mcp-tools.md) for related operations and the connected server for current schemas.
