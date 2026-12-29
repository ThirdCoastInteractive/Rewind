---
name: rewind-review
description: Prepare a Rewind clipping batch for human review, work through returned edits, reconcile decisions or propose changes to editing preferences. Use for revision queues, title or cover feedback, learning and profile rollback.
---

# Prepare and reconcile review

Read `get_clipping_job` for the assignment and its saved preferences. For standalone projects use `get_stitch_project`. For a strictly read-only audit, use saved project metadata, feedback and existing renders. Batch inspection and validation can append check history. Skip those calls, preview jobs and evidence writes when no new records are allowed. Check the connected tool schemas and supply a fresh `operation_key` for each editorial change. Reuse it only on an identical retry.

Reconcile older work by source identity, covered times, saved revisions and upload history. Inspect near matches across reimports, archived work and other formats. Explain any intentional excerpt from a longer piece. A match in Review does not prove publication. Check the channel video ID and status before calling it posted. Reprocess stale sources or renders where necessary and keep useful edits on the existing project. Never clear a duplicate warning by blindly starting over.

Read the latest feedback across all requested pages. Audit the same defect in related approvals when asked. Use the permitted return path before editing protected work. Keep the rest of each decision intact. Once requested fixes pass, return the saved revision to human review promptly and verify it appears there. Track the corresponding export separately, including after title or cover changes. Never resubmit an unchanged cut just to fill the queue.

## Prepare a batch

1. Compare `get_review_batch` with the requested projects. Respect every human decision and lock. Only a human may restore a dropped item. Leave approved, scheduled and published work untouched.
2. Run `validate_clipping_job` or `validate_stitch_project` on saved revisions. Use `get_validation_evidence` for the location and suggested repair. Fix confirmed blocking defects within the authorized scope. Explain editorial warnings in terms of the story or the requested batch. Identify unchecked evidence and what a reviewer still needs to see or hear.
3. Inspect [titles and covers](../rewind-clip/references/titles-and-covers.md), [audio](../rewind-clip/references/audio-review.md) and [platform concerns](../rewind-youtube-review/SKILL.md). Recheck the actual saved revision after every fix.
4. Run `prepare_review_batch` and read back the eligible set. When submission is requested, call `submit_review_batch` with the intended project IDs and `revisions` keyed by project ID. Reconcile results with `get_review_batch`. Report submitted, skipped and blocked items with links and next actions. Human reviewers decide approval. Stop at submission for a review request. Follow [calendar and publishing](../rewind-timeline-and-calendar/SKILL.md#apply-only-requested-changes) only for a separately authorized action with the required access.

## Resolve a return

Use `get_pending_revisions` and `get_editorial_feedback`. Record the exact note, category, marks, project revision and note version. A review time is on the reviewed project clock. Locate the reported moment with `get_edit_context` using `expected_revision` and `at_us` on that clock. If the reviewed revision has changed, reconcile the saved note against the new timeline first. A title complaint may concern a spoiled payoff, an inaccurate promise or the selected variant. Check the title and actual cover together before replacing either.

Preserve unrelated edits. Use [longform](../rewind-longform/SKILL.md) for extensions and [Shorts](../rewind-shortform/SKILL.md) for speaker framing or caption repairs. Check the reported timestamp and nearby cuts on the new revision. Revalidate, then reread the feedback. On changed notes, reconcile the new request before proceeding.

When resubmission is requested, use `respond_to_revision` with `project_id`, `operation_key`, `expected_revision`, `expected_note_version` and a precise `reason` explaining the change and verification. Check the resulting review status. If a defect remains unresolved, keep the request open and explain why.

For an assignment, once closure is requested and all decisions and tasks are accounted for, reconcile `get_clipping_job` and use `complete_clipping_job` at the current revision. Report closed deliverables and approved work separately. Completing an assignment never authorizes publication.

## Learn with permission

A reviewer may mean this cut, this assignment, this format, the whole show or the installation. Preserve that scope. Compare `get_approved_examples`, the resolved `get_clipping_profile` and `get_profile_history`. Use assignment overrides for temporary changes. Ordinary editors can `propose_profile_change` with the exact fields and reason. When importing a wiki preference, use `wiki_list` in the clipping tree first and attach the active `wiki_slug`. Keep the original page intact.

An agent applying lasting changes needs an administrator’s trusted credential with `mcp:write` and `clipping:profiles:write`. Preview `update_clipping_profile` with the target, expected revision and proposal's `feedback_id` or explicit values. Compare changes before applying with a new key. Verify the result and attribution. For a requested rollback use `restore_profile_revision` with the current revision and `restore_revision`. An active job keeps its snapshot until an explicit profile refresh.
