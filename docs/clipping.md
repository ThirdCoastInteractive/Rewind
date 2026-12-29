# Clipping in Rewind

Open **Clipping** to start an assignment or resume existing work. You can edit manually without a model, work with the built-in assistant when configured, or [connect an external agent](mcp.md).

## Start with the recording

1. Check the show's name, episode date and running time. Choose the complete episode and the formats you want. Look for existing projects before creating another cut. Recording a stream does not start an assignment.
2. Review the editing preferences and give this assignment any special instructions. For a full episode the defaults favor complete stories and 8–12 distinct Shorts of about 75–150 seconds. Keep relevant tangents, watch-alongs and commentary. A strong story can run outside the preferred range within the format's limits.
3. Compare proposed moments. Watch the setup and the last response, inspect viewer flags and check both sides of a break. Save ranges, a reason and the hook or payoff. An analysis suggestion becomes a project only after selection and assembly.
4. Review the episode coverage for missed returns, repeated passages and intentional reuse in Shorts. A gap may be the right editorial decision. Check unresolved mappings against the recording.
5. Finish the selected cuts in Stitch. Check moving faces and captions around camera changes, listen to the joins and compare titles with the actual cover at phone size. Let the title raise a question and the photo add a clue. Keep the answer in the cut.
6. Validate the saved revisions. Repair blocking issues. Weigh editorial warnings separately and inspect unchecked evidence. Prepare a batch for human review. A reviewer can return work with categories and timestamped feedback, drop it or approve it. Approval and publication are separate decisions.

## Check a moving speaker or a difficult join

In a linked project, open the edited frames and audio samples. Choose a range that starts just before the cut and ends after it. Include the moment the speaker leans farthest from the center. A single clear frame cannot establish that the rest of the shot is safe. Compare the source and portrait edit, then record a framing observation on the saved revision. Leave unavailable evidence unchecked.

Agents can request `preview_project_contact_sheet` or `get_review_audio_batch` with project time ranges, then use the returned task ID with `get_project_preview`. Cancel an unnecessary batch with `cancel_project_preview`. Review audio ranges can span at most four seconds each. Verify the returned revision before relying on the samples.

Use `record_validation_evidence` for each range. The optional `options.subject_box` uses fractional coordinates on the uncropped recording. Its `time_us` is the position in the edited project. Specify the segment when two clips overlap and the pane in a split layout. A concern prompts review. Only a human can confirm a mechanical defect. After repairing the crop, check the same point, the entrance and the exit, and verify that captions still follow speech. Keep platform, monetization, content and rights observations separate.

## Preferences and show knowledge

Preferences apply field by field from installation defaults through creator, show, channel and assignment. The saved assignment keeps its original values until you preview and explicitly refresh them. Review a proposed change at the narrowest useful scope. Use history to inspect attribution or restore a prior revision.

Use active pages in the **clipping** wiki for details that help an editor understand the show. Attach the creator or channel to a show page. Organize it around recurring people and relationships, running jokes and vocabulary, past events, production cues, examples of successful work and why the reviewer preferred them. Include how to spot a cold open, the first live line after a break and the camera carrying a visual gag. Keep measurable targets in the profile.

### Import an existing preference

1. Ask an editor to call `wiki_list` for the clipping tree and read the matching active page with `wiki_get`. If the show has no active page, use the recording and approved examples. Leave archived pages alone.
2. Identify each explicit preference, its intended scope and the evidence. For example, map “keep the host's argument” to `commentary: true`. Keep anecdotes on the page.
3. Call `propose_profile_change` with the active `wiki_slug`, scope, target, values and reason. This records the source revision for review and preserves the page.
4. Review `get_editorial_feedback` and `get_profile_history`. An administrator or expressly trusted editor previews `update_clipping_profile` with the proposal's `feedback_id` and expected revision. Apply the reviewed proposal using a new operation key. Verify the effective result with `get_clipping_profile`. Leave unwanted proposals unapplied.

## Working with agents

Start with `get_clipping_workflow` or `get_shortform_workflow`, including the source video, creator or channel. Give the agent the assignment and the intended stopping point. For example, “Find eight possible Shorts from this episode, keep the commentary, and wait for my selections.” Agents should checkpoint progress so another editor can resume without repeating saved edits.

See the [workflow migration guide](editorial-migration.md) and [MCP tool finder](../.agents/skills/rewind-clip/references/mcp-tools.md). The connected server's `tools/list` provides the current schemas.
