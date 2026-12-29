# Repeated YouTube publish calls

A confirmed project or export is idempotent across MCP, browser, and scheduler
calls. A repeated publish returns the existing YouTube ID, privacy, and scheduled
time without transferring media or emitting another publication event. This also
applies to private and scheduled videos and to retries after a disconnected client.
Remote visibility or a missing remote video never authorizes a new copy.

Creating another copy requires explicit `confirm=true` / `WithReuploadConfirm`.
Agents must use that only for a user-requested additional upload, never to retry,
reschedule, or change visibility. Calendar assignment and direct publishing share
the same project lock and upload claim. Each approval automation run should act
only on its triggering project; overlapping callers remain protected by the server.

Chapter assembly keeps a complete matching chapter block already in the authored
description, including when links or tags follow it, instead of appending it again.
