---
name: rewind-shortform
description: Cut a full Rewind episode into a batch of YouTube Shorts, turn one exchange into a portrait teaser, or extend existing Shorts. Use for commentary, watch-alongs, phone framing, captions and review.
---

# Cut Shorts from an episode or an exchange

Use Rewind MCP. Start with `get_shortform_workflow` for the source video, creator or channel. Read the show format for camera roles, embedded footage and opening or return cues. For an existing teaser, inspect its current revision and latest feedback before changing it.

## Plan the batch

For a shortlist, return the proposed moments without creating jobs, candidates or projects. For an edit, use [rewind-clip](../rewind-clip/SKILL.md) to start or resume the assignment. Follow the instructions, saved profile and show format. The following defaults apply where the profile leaves the choice open. For one named moment, deliver that exchange. For an open-ended request to cut Shorts from a substantial multi-hour episode, use these starting points.

- **Aim for 8–12 distinct Shorts** when the material supports it. Map the whole show with `get_context_windows` and check the chapters and source spans of related long-form projects. Look beyond the opening and the first few suggestions. A long watch-along can yield several Shorts if each makes a different point.
- **Favor 75–150 seconds** for a developed exchange. Give a strong argument, impression or running joke up to the guide's three-minute limit. Let a compact joke finish earlier. Skip padding, repeated setups and near-duplicate versions of the same punchline.
- **Lead with the show's commentary.** On a reaction show, build most of the batch around the host's takes, disagreements, predictions, impressions and callbacks. Include personal stories and studio mishaps for variety. If the list is mostly quick desk jokes, revisit the material the host watched.

Check `list_stitch_projects` by source for existing portrait edits and landscape parents. Use `get_approved_examples` to compare several finished Shorts from the same show for pacing and framing. Track each candidate's premise, source ranges, payoff, expected duration and parent. When feedback says “too short,” restore missing beats in the editable projects. When it says “more,” find additional independent stories. Do both when requested.

## Keep the commentary intact

Start with the editor's timestamp, `list_flagged_moments` or `suggest_teasers`. Read a bounded `get_transcript` and check `list_skip_sections`. Include the line or image that explains the reaction and the final reply. If the exchange crosses a break, keep the useful ranges in sequence. For a shortlist, return those ranges with the hook and payoff.

Open on the question, claim or action. Keep enough of the original clip for viewers to judge the host's point, then follow the argument through the last tag. For example, if the host predicts what a vlogger will say, keep the prediction, the vlogger opening the door, the actual line and the host's verdict. Check earlier setups and later returns before deciding where to stop. Leave off a separate teaser and end card.

Keep sharp criticism, satire and controversial subjects in context. Identify who said what. For a specific Community Guidelines concern, inspect the surrounding speech and visible text with [rewind-youtube-review](../rewind-youtube-review/SKILL.md). Trim or mask the problem locally where possible, then check that the join preserves the meaning. A bleep leaves a readable post on screen.

Use the source material that the host actually critiques. Keep the detail or replay that makes the point and trim unrelated playback. Avoid blanket copyright warnings or a one-minute cutoff for commentary. Flag concrete concerns such as an active claim or an uninterrupted song briefly and separately. [Fair use for criticism](https://support.google.com/youtube/answer/9783148) depends on the particular use.

Use `save_clip_candidates` for distinct stories. Keep the source ranges in microseconds and put a verified landscape parent in `evidence.parent_project_id`. Compare exact bounds with the parent before assembly. Respect overlap stops and continue with other stories.

Watch the whole Short cold. Keep a comprehensible setup, turn, payoff and room for the reaction. If the hook is a teaser, find its payoff in the full segment. Extend or set aside fragments that end before the joke lands. Time camera changes, a sourced visual or an effect to the line it supports. Preserve the actual speaker and the thing being discussed. Check close-ups through movement, caption clearance and any required chat blur on each layout. Keep routine date stamps and sidebars out of the portrait frame.

## Compose for a phone

Use `get_source_layout` and inspect frames at the setup, a camera change and the payoff. `suggest_stack_layout` proposes crops for one instant. Check the other instants before choosing crops.

| What carries the scene | What to check |
| --- | --- |
| Two people trading lines | Keep both faces within their camera borders. Check speaker changes and guests entering the frame. |
| Watch-along or critique | Stack the watched footage above the host when both matter. Keep the evidence legible and the reaction visible. Return to the host alone during a sustained riff. |
| Game, receipt or screen share | Give the decisive detail enough room to read. Move the host inset away from that detail. |
| Changing camera feed | Use segment-specific layouts or keyframes where a single crop loses the subject. |

When a Short belongs to a longer project, save the verified parent in `evidence.parent_project_id` on the candidate. Call `create_project_from_candidate` with the selected candidate’s `expected_revision` and `options.layout`. Supply both crops for a two-speaker layout. Check the saved relationship with `list_shorts_with_parents`. For revisions, edit the existing Short. Confirm caption alignment independently.

Read `stitch_inspect` after edits. Use `set_teaser_layout` with `expected_revision` and `operation_key` for layout changes. Use `style_teaser_captions` with `revision` and `operation_key` for phrase length and safe placement, `update_stitch_caption` for an individual line, and `preview_caption_frame` to inspect long lines and speaker changes. Compare missing words with the source transcript. Styling cannot repair audio timing.

## Check and deliver

Run `validate_stitch_project`. Queue `preview_project_contact_sheet` with `project_id`, `expected_revision`, a unique `operation_key` and the `job_id` if applicable. Use `get_project_preview` with the returned task and project IDs to inspect the rendered frames. Check phone-size frames on both sides of camera switches, including platform controls and caption margins. For a moving speaker, inspect the approach, the farthest movement and the return. When recording evidence is in scope, use `record_validation_evidence` with the project revision, reason and key. In `options` give `category:framing`, `status:concern` and the project range in `start_us` and `end_us`. Only a human can confirm a blocking framing defect. Preview crop keyframes or segment-specific crops while preserving caption timing. If a cut is necessary, check both halves of every crossing caption. Check for duplicate captions after replacing ranges.

When captions are enabled, burn in short spoken phrases. Listen across joins and the final line with [audio review](../rewind-clip/references/audio-review.md). Check overlapping voices, impressions and off-camera speech against the mix. Leave room for the laugh, sound effect or callback that completes the joke.

Follow [titles and covers](../rewind-clip/references/titles-and-covers.md). Pair a curiosity-driven title with a portrait cover that adds a clue and leaves the payoff for the Short. Check the phone-size render with platform controls in mind. For a returned edit, check the exact feedback timestamp and follow the [review handoff](../rewind-review/SKILL.md#resolve-a-return).

Report the total count, then each project link, runtime, revision and what was checked. Distinguish new Shorts from extended ones. If the batch is thin, explain which parts of the episode were explored and why the remaining candidates fell short. Keep a draft, review submission, export and public upload distinct. Use the [tool finder](../rewind-clip/references/mcp-tools.md) and live schemas for individual operations.
