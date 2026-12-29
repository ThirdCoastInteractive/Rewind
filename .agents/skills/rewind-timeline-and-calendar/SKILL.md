---
name: rewind-timeline-and-calendar
description: Trace a story across Rewind episodes, build a chronological compilation, inspect a publishing calendar, or place approved projects into open slots. Use for scheduling and series planning.
---

# Research a timeline or manage a calendar

Use Rewind MCP. Choose the relevant workflow below. Research, calendar inspection, scheduling and publishing have different effects.

## Trace a story

Use `get_clipping_workflow` for the shows involved. Resolve names with `search_people` or `search_topics` and find candidate events with `search_moments`. Query `get_timeline` by person or topic. Distinguish when an event occurred from the date a host discussed it.

Keep a source link, episode, source seconds and supporting quote or frame for each claim. Verify the setup and aftermath with `get_transcript` and `list_skip_sections`. Keep introductions, replies and callbacks needed to understand later scenes. Flag uncertain identities or disputed dates. For research alone, return the ordered evidence.

When a compilation is requested, follow [rewind-clip](../rewind-clip/SKILL.md) to find or start the assignment. For an ordered collection of existing timeline moments use `stitch_from_timeline` with `title` and selected `moment_ids`. It creates a review draft in occurrence order. It adds a date and show card between moments by default. Set `context_cards:false` when only certain date changes need context, then add brief month and year labels only where useful. Attach the saved project with `update_clipping_job` and verify the source mappings. Check the resulting sequence, context cards and transitions with `stitch_inspect`. Use the [clip workflow](../rewind-clip/SKILL.md) for trims, music, covers and review.

## Plan a publishing window

1. Resolve the requested publishing channel and time zone. Give `get_calendar` an explicit channel and RFC3339 bounds with offsets. Read existing items, locks, pins, open flags and versions. For a bounded week use `open_slots` on that view, splitting windows if you reach 200 results. For a specific kind, `find_open_slots` looks ahead 14 days and defaults to ten results. Filter to the requested interval.
2. For a plan or availability check, use `get_calendar` and `find_open_slots`. These refresh calendar data without assigning projects or generating review drafts. `get_series_needs` can create timeline drafts inside the lead time. Use it only when that effect is authorized.
3. Match `list_unscheduled_approved` results to slots. Check the saved review decisions. Use `get_review_batch` with `project_ids` when recording a fresh validation check is in scope. Both the cut and the selected rendered cover must be approved. Separate any `awaiting_cover` results. Check duplicates, series rules, censor settings and channel fit. Return the proposed local times and project links for a planning request.

Use the latest explicit notification preference for each authorized upload, including standalone and teaser Shorts. Check format calendars separately when they have independent cadences. Compare the current clock with the full slot date, time zone and offset. Skip expired slots and continue across midnight, month and year boundaries within the requested horizon. Recheck approval, revision, existing uploads and the next free slot just before writing. Read back the remote video ID, visibility and schedule before a retry.

When requested, match recent Shorts to the specific long video that continues the story. Confirm the destination is available and eligible in YouTube Studio. Set Related video there, save, reopen and verify the selection. Record unavailable matches separately.

## Apply only requested changes

- Calendar writes require separate write access beyond a clipping editor token. `assign_project_to_slot` uses the default publishing channel and accepts no `channel_id`. Confirm that the default matches the requested channel before assigning. If it differs or is unknown, return the plan and explain the mismatch.
- For a new assignment send `project_id`, `publish_at` with its RFC3339 offset, `agent_id` and `expected_version:0`. To move an eligible planned item use `reschedule_item` with `calendar_item_id`, `publish_at`, `agent_id` and the current item version as `expected_version`. Recheck the slot before writing.
- Respect human pins and locks. On a version conflict, reread the calendar. Stop on `retryable:false`, a duplicate, or `allowed_action:stop`. Never force a slot or silently select another channel.
- Verify the resulting item in `get_calendar`. Report the channel, local date and time, time zone, project and returned state. `scheduled_in_rewind` means the local plan is saved. It does not confirm a platform upload.
- For an explicitly requested upload, check the approved revision, cover and rendered export. Inspect `list_not_uploaded` for an earlier upload on any export of the project. Follow the returned `allowed_action` and the [upload recovery guide](../../../docs/youtube-upload-recovery.md) before retrying an uncertain transfer. Report the actual platform result and visibility.

See the [tool finder](../rewind-clip/references/mcp-tools.md) for series controls and publishing operations. The connected server supplies current schemas.
