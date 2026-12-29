# Confirm an alternate cut in Stitch

A working timeline may deliberately reuse part of another project. When `stitch_apply` encounters `overlap_needs_override` on a supported edit, it saves a proposal and returns `allowed_action=request_approval`. The timeline stays unchanged until confirmed. A dry run never stages a proposal. A duplicate classified as `existing_work` cannot be overridden.

## Confirm in the editor

Open the working project in Stitch and select **Pending edit**. The dialog shows the review note, proposed change, before and after durations, shared footage, source ranges, and timed captions. Check the approval box and select **Apply alternate cut** to save one revision. Closing the dialog leaves the proposal available.

## Forward approval through an agent

1. Call `stitch_confirm_overlap` with just `project_id`, using the working project's `pending_project_id` from the refusal. The original refusal's `project_id` identifies the other project.
2. Check the proposed timeline, shared duration and other project. Obtain the user's explicit approval for that overlap. Never infer approval from a general editing request.
3. Call `stitch_confirm_overlap` with the same `project_id`, the returned `proposal_digest` and the user's words in `user_approval`. The account needs write access and permission to edit the project. The agent attests to the user's instruction. Rewind records the account, approval text, agent identity, other project and overlap in edit history.
4. Verify the saved revision. If the user requested a return to review, use `respond_to_revision` with the current note version and saved revision. Confirmation alone does not authorize publication.

The latest proposal for each project lives under `EXPORTS_DIR/.stitch-proposals`. A different proposal, revision, feedback version, overlap or project state invalidates the previous confirmation. Inspect again if the cut changes. The server accepts a bounded set of timeline, caption, overlay and censor operations. If no proposal was staged, follow the returned action.
