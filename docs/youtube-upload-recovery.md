# YouTube upload recovery

Upload state belongs to the project as well as the rendered export. A newer
render can be blocked by an older export's upload record. `list_not_uploaded`
includes that record as `upload_export_id`, together with `upload_updated_at`,
`state`, and `allowed_action`.

Authorizing one attempt leaves the remote outcome `unknown`. The actual atomic
upload claim changes the row to `uploading` and consumes the authorization.
Refreshing the authorization timestamp is not evidence of a running transfer.
A later browser or MCP publish call can consume the saved permission once for
the project's newest ready export, including after the original browser disconnects.

When `allowed_action` is `publish_export_to_youtube`, use the returned
`authorized_export_id` as that tool's `export_id`. It identifies the newest ready
render, not the older upload holding the project. Recovery copies the saved
permission onto that render and consumes it in the same transaction that claims
the upload. Older stuck attempts remain as stopped audit records with their
replacement export ID. Requests for older renders point to the newest export.
A concurrent transfer still returns `wait`. Recovery honors the caller's privacy
and publish time and rechecks the new render's publication policy. The browser
recovery action keeps the project's title, description, tags, chapters, and playlist.
Agents can call `authorize_youtube_upload_recovery` with `project_id` and a reason after checking an unknown or stale outcome. It requires write scope and project access, records the authenticated user and reason, and returns the newest `authorized_export_id` without transferring media. Active transfers and known accepted video IDs cannot be overridden by this tool. The next publish call consumes permission once; no browser reauthorization is required.

Migration 253 repairs legacy `uploading` rows with unconsumed authorization to
`unknown`. It does not start transfers or consume the saved permission. Recovery
forms display blocked results as well as errors and confirmed uploads.

## Repeated publish calls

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
