# Stitch downloads and YouTube connection

Ready queued Stitch previews and exports returned by `stitch_render_status` have a signed `asset_url` valid for one hour. The signature is bound to the job, render kind, and stream path. Anonymous HEAD and Range requests work while the capability is valid. A normal MCP bearer request checks project access and source permissions. `stitch_frame` now renders synchronously and returns its PNG inline; it does not create a render job or asset URL.

`get_export_download` accepts exactly `project_id` and `job_id`. It requires access to the project and a ready file, and returns an absolute signed attachment `url`, Unix `expires_at`, `mime`, and `bytes`. Attachment signatures cannot be reused on stream paths. Editor-granted project exports also appear in `/exports`; `/jobs` remains download and analysis activity.

Set `BASE_URL` to the public HTTP(S) origin of the instance, such as `https://rewind.example.com`. Compose passes it to the web service; when unset, Compose uses localhost and the configured web host port. This origin supplies absolute download URLs and the OAuth callback, independently of request Host headers.

## Export order and censor checks

New Stitch exports use the duration of the selected range or the whole timeline. Portrait cuts and cuts under 60 seconds enter priority bands 90–99 in 30-second steps, ahead of ordinary jobs at 100. An explicit priority takes precedence. Replaying the same request preserves the queued order unless the caller supplies a priority.

Before encoding, the worker attempts source timing repair and checks the censor decisions for the exported window. Missing or unconfirmed flagged words stop the job with the first affected source and output times. Inspect the saved censor evidence, use `repair_transcript_words` to check the source, and retry after repair. Audio verification still runs on the final rendered file.

## Verify a YouTube upload

Administrators with `mcp:read` can call `get_youtube_video_metadata(video_id)` for live metadata on an owned upload, including private and scheduled videos. Use YouTube IDs. Supply `account_id` from `youtube_credential_status` when multiple accounts are connected. Chapters come from timestamp lines in the description. The [video resource](https://developers.google.com/youtube/data/reference/rest/v3/videos) reports whether the uploader supplied a custom thumbnail. If YouTube omits that field, the status is `unknown`.

`set_related_video(short_id, parent_video_id)` checks both uploads belong to the same channel and reports whether the parent is public or unlisted. It returns a Studio URL and `applied=false`. [YouTube Studio](https://support.google.com/youtube/answer/14075157?hl=en) requires advanced feature access for the final edit. The [Data API update method](https://developers.google.com/youtube/data/reference/rest/v3/videos/update) does not expose this setting.

## Connect YouTube

An administrator opens `/admin/youtube`, saves the YouTube OAuth client ID and secret with an optional channel binding, then selects Connect on that saved account. The account table shows Connected when a refresh token is stored. Secrets are never displayed again.

Register `https://YOUR_REWIND_HOST/admin/youtube/callback` as the OAuth client's redirect URI in Google Cloud, matching `BASE_URL`. Enable YouTube Data API v3. If the consent screen is in Testing, add the consenting administrator as a test user.

Connect and callback require an administrator session. State expires after ten minutes and must match the initiating browser cookie and administrator. Restart Connect if that window expires. A declined authorization returns to the YouTube settings page without storing a token.

`publish_stitch_youtube` accepts project owners, administrators, and explicit editor grants through the same project access resolution as rendering. `publish_export_to_youtube` also accepts an explicit Stitch editor grant. Both tools use the stored YouTube credentials and accept private, unlisted, public, or scheduled visibility; privacy defaults to private, and scheduled uploads require a future `publish_at` and stay private until then. Both accept the optional `notify_subscribers` boolean, which defaults to `false`. Set it to `true` for a selected long-form upload or related Short, and leave it `false` for bulk clips. This setting is sent when creating the YouTube upload; it does not update the notification setting for visibility edits to an existing upload. YouTube documents `notifySubscribers` as an upload request parameter in [`videos.insert`](https://developers.google.com/youtube/data/reference/rest/v3/videos/insert). It requests whether YouTube sends a subscriber notification about that new upload. Visibility changes require `mcp:write` and either administrator access or access to the tracked upload; scheduling requires a private, never-before-published video. Analytics requires `mcp:read` and the YouTube Analytics read scope. Reconnect the account with that scope if analytics access is denied. YouTube credentials must be stored and connected by an administrator first; without a connected account the tool returns `youtube_not_configured` and uploads nothing.

The MCP management tools `create_youtube_playlist` and `delete_youtube_video` require administrator access and `mcp:write`, using the shared connected credential store. Playlist creation accepts a title, optional description, and `private`, `unlisted`, or `public` privacy (default `private`). Creation is not idempotent: if a response is ambiguous, check the account's playlists before retrying to avoid duplicate playlists.

`delete_youtube_video` is explicitly destructive and permanently deletes the video from YouTube after verifying the selected account owns the video's channel. It affects YouTube only; Rewind archive files and video records are never deleted. After confirmation, `local_tracking_synced` means Rewind's upload tracking update succeeded; this is also true when no upload tracking record existed, and deletion does not create one. If tracking update fails, the result still reports `deleted: true` with `local_tracking_synced: false` and a warning. Related-video edits remain a YouTube Studio task because the public videos.update API does not expose that setting.

## stitch_frame accepted fields

Pass `project_id`, `revision`, `operation_key`, and `frame_time_us`. The call returns PNG image content and metadata including the canvas size and the layout active at the requested time. Optional fields are `format` (PNG), `quality`, `caption_mode`, `word_highlight`, and `censor`. The optional censor object accepts `enabled`, `mode`, `mask`, `mild`, `extra`, `allow`, `pad_ms`, `tone_hz`, and `clip`.

Do not pass `scope`; it is not a frame-tool field. Although `start_us` and `end_us` are recognized to provide a useful error, frame rendering rejects ranges. Use `stitch_preview` with a range of at most fifteen seconds.
