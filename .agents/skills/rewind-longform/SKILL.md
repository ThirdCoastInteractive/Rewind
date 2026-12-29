---
name: rewind-longform
description: Cut a full Rewind episode into substantial landscape Stitch stories or extend an edit after feedback such as “way too short.” Use for episode coverage audits, omissions, repeated footage, full segments, watch-alongs, callbacks, show-specific pacing, and revisions that must preserve chapters and local mutes.
---

# Cut complete stories

Use Rewind MCP. Call `get_clipping_workflow` with the known source, creator or channel. Read the assignment snapshot and resolved profile with `get_clipping_job` and `get_clipping_profile`. Use the show page for context. Use [rewind-clip](../rewind-clip/SKILL.md) for assignment and assembly, then [rewind-review](../rewind-review/SKILL.md) for requested submission. For a planning request, stop at the proposed cuts.

## Learn the show before choosing lengths

1. Resolve the recording with `search_library`, `list_show_videos` or `list_channel_videos` and `get_video`. For “latest,” compare episode dates, titles, duration and playable sources. Distinguish a reupload, excerpt or trailer from a new full show. State any uncertainty about a newer unavailable episode.
2. Check `list_stitch_projects` by source and `list_clips` for work already underway. Start with `get_approved_examples`. For comparison, search by show title with landscape orientation, follow cursors and verify the show from source IDs. Results are ordered by edit time. Use `get_stitch_project` to distinguish approved or posted work from drafts.
3. Aim for five or more comparable finished stories when available. Separate watch-alongs, monologues and compilations. Report sample size, median and range of final runtimes. Inspect how they introduce the topic, handle digressions, return from breaks and finish. Compare teasers, titles, covers, chapters, credits and end cards. With few examples, give the actual durations and qualify the inference.
4. Keep a short working note with show, date, format, comparison links, lengths, reviewer wording and what changed. Distinguish a direct preference from an inference. Use `get_editorial_feedback` and [rewind-review](../rewind-review/SKILL.md) for preference proposals. Keep private notes out of public metadata.

Keep the complete subject together when the show calls for it, even across a long discussion. Distinguish the opening tease from the later story. When using a separate preview montage, mark only the preview “COMING UP” if the format calls for it. Check the last preview frame and first regular frame. Keep ordinary footage clear of teaser graphics, decorative panels and dates. For a compilation, briefly show month and year only where a change needs context.

Cut between cameras, watched material and reactions at meaningful beats. Check the start, middle, end and largest movement of every close-up, including older cuts sent back for other reasons. Watch for clipped faces, extra people on the edge and live chat returning after a layout change. Track required blur over the affected area and interval, including teaser repeats.

## Start with the whole story

Map the full recording with `list_skip_sections`, `list_flagged_moments` and `get_context_windows`. Track uncovered windows. Read bounded `get_transcript` ranges around the lead-in, each change of subject and the ending. Check `get_video_contact_sheet` and `get_video_frames` for what the host sees, especially during quiet stretches and replays.

For each topic, identify the first premise, introductions, developments, interruptions, returns, final response and last laugh. Search earlier for the setup of a late highlight and later for callbacks. In a watch-along, retain enough of the watched event for the reaction to make sense. Check how much is uninterrupted third-party playback. Keep detours that build a joke or explain a later observation.

When a cut is too short, compare its actual source spans with that full arc. Restore missing beats in the existing project where editable. Split only when the next story has its own premise and payoff. Explain unusually short choices from the material. Avoid filling time with unrelated talk.

## Preview omissions before saving

Build a proposed sequence in playback order. For each removal record the source interval, last retained words or action, next retained words or action, reason and resulting project time. Include leading and trailing omissions. Describe sensitive lines without repeating private information.

- Read across both sides of each join. If a pronoun loses its subject or an answer loses its question, restore context or move the cut. Check syllables and room sound.
- Use [episode coverage](references/episode-coverage.md) to find a missing return, skipped story or duplicated footage. Compare proposed and previous runtimes.
- For risky passages use [rewind-youtube-review](../rewind-youtube-review/SKILL.md). A local omission may preserve the surrounding story. Reassess the meaning of the two lines now adjacent.

## Save without losing editorial work

Read `get_stitch_project` and the current review state first. Leave human review alone during an audit. Respect locks, approved, dropped, archived, scheduled and published work. Use `stitch_inspect` on the editable project and record its revision and resolved playback order.

- Compare the saved cut against the selected candidate and `get_episode_coverage`. Locate missing beats and nearby source evidence with `get_edit_context`. A teaser and the main story may use the same source second. Specify the affected occurrence.
- Use `preview_edit_changes` with `project_id`, `expected_revision` and the proposed source `ranges` in microseconds. Each range needs `video_id`, the full extended `start_us` and `end_us`, and a unique target segment ID in `role`. Check duration, restored footage, transitions, chapters, captions, manual silences, overlays, music and end cards. Resolve ambiguous or unsupported moves before applying.
- Pass the same ranges and revision to `extend_stitch_project` with the returned `preview_hash` in `options.preview_hash` and a fresh `operation_key`. Preview again if anything changed. Verify the saved timeline, first and last frames, chapter starts and audio at every new join. If an item cannot be preserved, stop and report the affected range.
- Checkpoint the resulting revision and remaining checks. After interruption, compare `stitch_history` and the saved project with the assignment before retrying. Honor overlap responses and locks.

## Write the title and cover together

Follow [titles and covers](../rewind-clip/references/titles-and-covers.md). Build curiosity around the main story and save the answer for the video. On the landscape cover, keep the key prop or watched moment readable alongside the host’s expression. Check the pair at phone feed size. For a returned edit, check the exact feedback and follow the [review handoff](../rewind-review/SKILL.md#resolve-a-return).

## Deliver the cut

Check the opener, every changed join, last laugh, end card, selected cover, title, description, credits, tags and playlist against the guide. Use [audio review](../rewind-clip/references/audio-review.md) for the saved mix. Recompute coverage from saved revisions. Return each project link, runtime, restored story beats, important omissions and pending checks. Follow the requested review stage. Export or publish only when requested.
