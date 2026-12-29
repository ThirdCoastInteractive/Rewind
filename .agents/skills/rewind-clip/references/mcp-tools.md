# Rewind MCP tool finder

Start with `get_clipping_workflow` or `get_shortform_workflow`. Check `tools/list` for complete schemas, units and permissions. Changes to assignments need a unique `operation_key`. Repeat the same request and key after a lost response.

## Archive operations and other tools

**`add_tag`** — Add a tag to a video by name.

**`analyze_follows`** — Run decline analysis on every enabled follow.

**`assert_commenter_link`** — Operator assertion that two commenters are linked (kind=user).

**`create_context_window`** — Create a sparse, overlap-safe Context Window.

**`create_grok_bot_webhook`** — POST your account's events to a Grok Bot routine.

**`create_webhook`** — Create an https webhook for your account.

**`current_time`** — Return today's date and the current time.

**`delete_channel`** — Delete each video on a channel that still has a source, generated files, or a library row.

**`delete_video`** — Delete one video's source file now.

**`delete_webhook`** — Delete one of your webhooks and its delivery log.

**`follow_channel`** — Watch a channel or playlist URL.

**`get_channel_comment_engagement`** — Harvested comment engagement for a channel: comments per 1k views, organic vs raid/copypaste/sock-suspect.

**`get_channel_graph`** — Channel relationship graph as nodes and edges.

**`get_channel_neighborhood`** — 1-hop in/out edges around a channel, including unresolved URLs.

**`get_commenter`** — Return a commenter dossier (identity, score rollup, flags, campaigns, style neighbors, evidence URIs).

**`get_osint_workflow`** — Start here for the archive OSINT desk.

**`get_video_comment_tone`** — Per-video comment score rollup plus up to 10 sample scored comments.

**`index_x_replies`** — Index public replies on an archived X status URL via yt-dlp.

**`inspect_settings`** — Administrator only: inspect live settings, definitions, and service application status.

**`list_commenter_comments`** — Paginated comment citations (kind=comment) for one commenter.

**`list_events`** — Domain events after since (RFC3339): episode.ready, video.created, video.download_failed, job.completed, job.failed, video.ready_for_clipping, stitch.project_created, stitch.project_updated, stitch.review_submitted, stitch.review_sent_back, stitch.review_approved, stitch.review_dropped, stitch.review_returned, stitch.review_withdrawn, stitch.review_reopened, stitch.review_revised, stitch.review_unlocked, export.completed, export.failed, live.started, live.ended, youtube.published, and youtube.failed, plus moment.*, topic.*, and wiki.distill.

**`list_follows`** — List watched (followed) channels.

**`list_osint_flags`** — List OSINT flags.

**`list_shorts_with_parents`** — List owned short stitch projects with parent and YouTube ids.

**`list_webhook_deliveries`** — Delivery log for one of your webhooks.

**`list_webhooks`** — List your account's webhooks without secrets or header values.

**`protect_channel`** — Protect or unprotect one channel and its videos from storage deletion.

**`protect_video`** — Protect or unprotect one archived video from storage deletion.

**`redeliver_webhook`** — Queue one logged delivery again for one of your webhooks.

**`refresh_video_metadata`** — Re-enqueue an archived video source to refresh metadata.

**`request_retry`** — Create a retry request for an authoritative thumbnail or overlay target.

**`retry_download`** — Retry your failed video or playlist download using the original job ID and settings.

**`search_commenters`** — Search archived commenters by display name, author_id, or author_url.

**`search_comments`** — Search comments on one video, one uploader, or the whole library.

**`set_agent_status`** — Name and describe your current authenticated MCP session for the live Agents page and activity log.

**`set_project_parent`** — Set or clear parent_project_id on an owned stitch project.

**`set_video_automation_hold`** — Pause or resume automatic work on one archived video.

**`suggest_channel_links`** — Exact cross-platform creator candidates among existing channels; no fuzzy matches or automatic grouping.

**`test_webhook`** — POST a webhook.test event to one of your webhooks and record the result.

**`unfollow_channel`** — Stop watching a channel URL or watch id.

**`unwatch_commenter`** — Remove a commenter from the caller's watchlist.

**`update_context_window`** — Update Context Window bounds or metadata.

**`update_settings`** — Administrator only: atomically update validated operational settings.

**`update_webhook`** — Replace url, event_types, filter, active, description, and auto_clip on one of your webhooks.

**`watch_commenter`** — Add a commenter to the caller's watchlist.

**`whoami`** — Return the authenticated MCP actor, token, and session identity.

## Assembling clips, portrait cuts and compilations

**`archive_clips`** — Set archived_at on clips by id and/or by video_id, older_than days, and unused_in_projects.

**`archive_stitch_project`** — Archive an owned stitch project.

**`archive_stitch_projects`** — Archive up to 50 owned stitch projects.

**`cancel_stitch_exports`** — Cancel accessible queued exports by IDs or legacy job/project/folder/orientation/date filters; dry_run previews the count and confirm_token=delete is required to apply filtered bulk cancellation.

**`check_teaser`** — Check owned teaser structure, timing, caption presence, and source media readiness.

**`claim_range`** — Reserve [start,end) in source seconds before cutting.

**`clear_source_layout`** — Clear the saved source layout for one accessible video.

**`create_clip`** — Mark a clip on a video (in/out range) so it appears in the clip bank.

**`create_stitch_folder`** — Create a stitch folder owned by the authenticated user.

**`create_stitch_project`** — Assemble an editable stitch project from 1–100 owned clip ids in order.

**`create_teaser`** — Create an owned editable canonical Stitch teaser from selected source ranges.

**`delete_caption_preset`** — Delete one of your caption presets using expected_updated_at from list_caption_presets.

**`delete_clips`** — Delete explicit clip rows owned by the authenticated user.

**`delete_stitch_export`** — Deletes the rendered file and the export record.

**`delete_stitch_folder`** — Delete a stitch folder owned by the authenticated user.

**`delete_stitch_project`** — Delete an owned Stitch project.

**`delete_stitch_render_job`** — Cancel a queued or running stitch render.

**`fork_stitch_project`** — Copy an owned stitch project, including clips, crops, tracks, automation, markers, and the master bus.

**`get_caption_import`** — Read whether asset catchup imports caption sidecars.

**`get_clipping_workflow`** — Get the clipping guide and any show format for the supplied source, creator, or channel.

**`get_shortform_workflow`** — Get the clipping guide, any matching show format, and tools for making a portrait clip.

**`get_source_layout`** — Read the saved screen and host crop layout for a source video.

**`get_stitch_alignment_status`** — Read an owned Stitch alignment job.

**`get_stitch_captions`** — Read captions on an owned Stitch project.

**`get_stitch_export`** — Read one accessible export's progress, ETA, speed, poster, event timeline, and recent log lines.

**`get_stitch_export_queue`** — Read accessible queue counts by lane, worker pause/concurrency, processing IDs, and recent actions.

**`get_stitch_project`** — Return an owned stitch project's title, format, segment list (clips, title cards, transitions), YouTube description, tags, chapters, and playlist.

**`list_caption_presets`** — List your global and show-specific caption presets.

**`list_stitch_access`** — List the owner and editors for a stitch project you own or can edit.

**`list_stitch_folders`** — List stitch folders owned by the authenticated user.

**`list_stitch_projects`** — List stitch projects owned by the authenticated user.

**`list_stitch_review`** — List stitch projects on the Review page.

**`move_stitch_export`** — Move one accessible queued export to top/bottom or before/after another job.

**`move_stitch_project`** — Move an owned stitch project into an owned folder.

**`pause_stitch_worker`** — Pause the export worker.

**`preview_caption_frame`** — Render one caption preview PNG for an owned Stitch project revision and return a signed asset_url.

**`publish_stitch_youtube`** — Upload an owned ready stitch render through Rewind's shared YouTube upload tracker.

**`rename_stitch_folder`** — Rename a stitch folder owned by the authenticated user.

**`reorder_stitch_exports`** — Reorder accessible queued jobs by an ordered ID run, or move one job before/after another.

**`request_stitch_alignment`** — Queue owned WhisperX caption alignment with an expected project revision.

**`restore_clips`** — Clear archived_at on clips by id and/or by the same filters as archive_clips.

**`resume_stitch_worker`** — Resume the export worker.

**`retry_stitch_export`** — Compatibility alias for retry_stitch_exports.

**`retry_stitch_exports`** — Retry accessible failed or safely cancelled exports and preserve priority.

**`return_stitch_from_review`** — Withdraw your own pending submission from human review and return the project to working.

**`return_stitch_to_review`** — Send an approved stitch project you can edit back to review.

**`save_caption_preset`** — Create or update one of your caption presets, optionally scoped to a show.

**`set_caption_import`** — Turn caption sidecar import during asset catchup on or off.

**`set_stitch_concurrency`** — Set concurrency from 1..32 or change it by step +1/-1.

**`set_stitch_export_priority`** — Set priority for accessible queued jobs using tier high/normal/low or precise priority 0..1000.

**`set_stitch_export_worker`** — Compatibility wrapper for pause/resume and worker concurrency.

**`set_teaser_layout`** — Apply a revisioned teaser canvas or segment layout using normalized crops.

**`share_stitch_project`** — Grant a user editor access to a stitch project you own.

**`stitch_apply`** — Use upsert_overlay for overlays and omit font for a random display face on new text layers.

**`stitch_audio_preview`** — Render a mixed WAV of an owned stitch range and return a signed asset_url.

**`stitch_candidate_preview`** — Dry-run stitch operations against an owned project and return one PNG frame or a short MP4.

**`stitch_confirm_overlap`** — Inspect a pending alternate cut with project_id alone.

**`stitch_effect_catalog`** — List timed picture effects, cut transitions, and reaction inset recipes for stitch_apply.

**`stitch_export`** — Queue an immutable export of an owned Stitch project at an explicit revision.

**`stitch_export_batch`** — Queue immutable exports for up to 20 owned Stitch projects.

**`stitch_frame`** — Render and return one PNG frame immediately at an explicit timestamp for an owned Stitch revision.

**`stitch_from_timeline`** — Build a review stitch from moments, in occurred_at order, with context cards between them.

**`stitch_history`** — Read owned stitch edit history.

**`stitch_inspect`** — Inspect an owned stitch project.

**`stitch_list_exports`** — List accessible Stitch export, frame, and preview jobs with keyset pagination, filters, progress, ETA, poster and asset URLs.

**`stitch_mix_meter`** — Measure integrated LUFS, short-term LUFS, loudness range, and true peak for an owned stitch range.

**`stitch_preview`** — Render and return an immediate bounded MP4 preview for an owned Stitch project revision.

**`stitch_redo`** — Redo the latest shared Stitch edit.

**`stitch_render_status`** — Read status for an owned Stitch render job.

**`stitch_undo`** — Undo the latest shared Stitch edit.

**`stitch_wait`** — Wait for a project change, then reread authoritative state.

**`style_teaser_captions`** — Format owned Stitch captions for a 9:16 teaser.

**`suggest_stack_layout`** — Propose a two_speakers or screen_hosts layout for a vertical short from stored face boxes.

**`suggest_teasers`** — Find bounded short-form teaser candidates from indexed transcript evidence.

**`unarchive_stitch_project`** — Return an owned archived stitch project to the library list.

**`unlock_uploaded_stitch`** — Return an uploaded stitch project to working so it can be edited and exported again.

**`unshare_stitch_project`** — Revoke editor access to a stitch project you own.

**`update_stitch_caption`** — Edit caption text, start, end, or position on an owned Stitch project.

**`update_stitch_project`** — Update an owned stitch project: set title (revisioned; requires expected_revision and operation_key) and/or YouTube description, tags, chapters, and playlist (metadata-only updates do not bump revision).

**`upload_youtube_captions`** — Administrator only: upload a Rewind transcript to a YouTube video the connected account owns.

## Building covers and working with their assets

**`add_thumbnail_clipart`** — Pin one library clipart version on a thumbnail.

**`add_thumbnail_layer`** — Append a validated frame, bar, or text layer.

**`add_thumbnail_plate`** — Pin one library plate on a thumbnail.

**`add_thumbnail_sticker`** — Add a FreeSVG drawing as an SVG sticker layer.

**`archive_library_asset`** — Archive a library catalog row.

**`cancel_image_job`** — Cancel one image_gen job.

**`capture_subject_mask`** — Store one subject matte when the segmenter is already installed.

**`create_library_upload`** — Open a one-hour library upload.

**`create_thumbnail`** — Create a durable draft from an accessible Stitch project using yt, long, or short size and a built-in layout; optional spec import requires explicit source mappings.

**`crop_thumbnail_layer`** — Crop or pan/zoom a real video frame layer in source reference coordinates.

**`cut_thumbnail_background`** — Cut the frame layer selected by index.

**`delete_library_version`** — Delete an unreferenced library version.

**`delete_thumb_style`** — Delete a saved thumb style for the actor.

**`delete_thumbnail`** — Delete a draft or rendered thumbnail on an unlocked project.

**`delete_thumbnail_layer`** — Delete one layer from the editable thumbnail spec.

**`delete_thumbnail_template`** — Delete a thumbnail template by key.

**`describe_thumbnail_editor`** — Read-only thumbnail editor catalog.

**`describe_thumbnail_templates`** — List template enums plus stored templates and show themes.

**`finalize_library_upload`** — Store PNG bytes for one upload id.

**`get_image_job`** — Read one image_gen job.

**`get_library_asset`** — Read one library asset head.

**`get_thumbnail`** — Get an authorized thumbnail and its current revision.

**`get_thumbnail_template`** — Read one thumbnail template by key.

**`import_library_url`** — Import a public PNG or JPEG into the library.

**`import_thumbnail_spec`** — Import an existing portable thumbnail spec with explicit source mappings and explicit legacy conversion opt-in.

**`library_stats`** — Counts and storage totals for this Rewind library.

**`list_fonts`** — List installed caption font families and available weights.

**`list_library_assets`** — List library plates and clipart visible to this owner, including shared rows.

**`list_thumb_styles`** — Read-only thumbnail styles.

**`list_thumbnail_examples`** — Read-only worked thumbnail calls an agent can copy.

**`list_thumbnail_templates`** — List thumbnail templates.

**`list_thumbnails`** — List thumbnails in an accessible Stitch project.

**`make_thumbnail`** — Compatibility alias using real frames and the shared server-side JPEG thumbnail renderer; dry_run performs no writes.

**`make_thumbnail_variants`** — Render several thumbnail templates for one hook.

**`move_thumbnail_layer`** — Move, resize, snap, or semantically place a layer using output-pixel geometry.

**`redo_thumbnail`** — Redo the most recently undone history action if the supplied revision is current.

**`render_thumbnail`** — Render JPEG output through the shared server renderer and attach it as an immutable Stitch asset.

**`reorder_thumbnail_layer`** — Move a layer to another stack index.

**`repair_safe_zone`** — Move short-format text, bordered panels, and photo frames so face centers land in the safe zone.

**`save_library_asset`** — Save a PNG into the library as a new immutable version.

**`save_thumb_style`** — Save a validated project style preset.

**`save_thumbnail_template`** — Save a thumbnail template.

**`search_clipart`** — Search FreeSVG drawings for a thumbnail sticker.

**`search_library_assets`** — Search library plates and clipart by title.

**`set_project_thumbnail`** — Set the rendered thumbnail selected by this Stitch project.

**`set_thumbnail_bobblehead`** — Set head_scale on the frame layer selected by index.

**`set_thumbnail_border`** — Set the border on the frame layer at index.

**`set_thumbnail_frame`** — Change the source video and timestamp for a frame layer after authorization.

**`set_thumbnail_grade`** — Set saturation and contrast on the frame layer at index.

**`set_thumbnail_layer_lock`** — Lock or unlock one thumbnail layer.

**`set_thumbnail_layer_visible`** — Show or hide one thumbnail layer.

**`set_thumbnail_layout`** — Change the layout preset and resolve semantic placements.

**`set_thumbnail_mask`** — Point a frame at a loose crop, a face crop, or a stored subject mask.

**`set_thumbnail_pop`** — Apply sticker, shout, float, or pile to the frame layer selected by index.

**`set_thumbnail_shadow`** — Turn the card shadow on or off for the frame layer at index.

**`set_thumbnail_style`** — Select a built-in or saved style and apply explicit style overrides.

**`set_thumbnail_text`** — Set text words, font size (size or font_size), and maximum width (maxw) on a text layer.

**`set_thumbnail_tilt`** — Tilt the frame layer at index.

**`set_thumbnail_vignette`** — Turn the vignette on or off for the frame layer at index.

**`set_youtube_thumbnail`** — Administrator only: set the cover on a YouTube video the connected account already owns.

**`submit_image_job`** — Queue one SDXL-Lightning background or clipart.

**`suggest_thumbnail_frames`** — Suggest candidate source timestamps when the cover moment is unknown.

**`template_from_thumbnail`** — Build a thumbnail template from a poster spec.

**`thumbnail_history`** — List immutable edit and render history for an authorized thumbnail.

**`undo_thumbnail`** — Undo the active history action if the supplied revision is current.

**`update_thumbnail_template`** — Update a thumbnail template.

**`upload_font`** — Administrator only: install one .ttf or .otf (max 5 MiB) for captions and titles.

## Captions, sound and background processing

**`align_transcript_words`** — Inspect source ranges for a transcript.

**`analyze_audio_markers`** — Detect beats, downbeats, onset hits, and approximate loudness from stored waveform peaks.

**`cancel_download`** — Cancel an owned queued or processing download.

**`cancel_frame_jobs`** — Cancel queued frame, preview, and thumbnail stitch jobs the caller can access.

**`cancel_ml_job`** — Cancel one ML job, including an in-flight run.

**`censor_recheck_exports`** — Read-only report for the latest finished export of each Stitch project.

**`censor_reexport`** — Queue a fresh export of each project's current revision with censor turned on.

**`check_export_censor`** — Read stored timing and rendered audio checks for one Stitch export.

**`check_transcript_quality`** — Read caption quality for the preferred transcript, ignoring YouTube auto-caption tracks.

**`clear_ml_queue`** — Cancel queued, waiting, and in-flight ML jobs.

**`delete_ml_job`** — Delete one queued or failed ml_jobs row.

**`enqueue_audio_events`** — Queue sound-event detection for one archived video, even when a set already covers the file.

**`enqueue_comment_classify`** — Enqueue ML job kind=comment_classify for a video.

**`enqueue_context_windows`** — Queue context-window generation for the current transcript of a video and put it ahead of background demand work.

**`enqueue_download`** — Enqueue a URL for archival.

**`enqueue_missing`** — Queue the workflows this archived video is still missing: captions, sound events (when enabled), speakers (when enabled), and context windows.

**`enqueue_sound_events`** — Queue sound-event detection for one archived video, the same job the archive enqueues for a new file.

**`enqueue_speech_tone`** — Enqueue ML job kind=speech_tone for a video.

**`enqueue_transcribe`** — Queue full-video or bounded-range speech transcription.

**`get_audio_events`** — List audio events for one video.

**`get_audio_peaks`** — Loudness samples for a range (max absolute amplitude, 0–1) plus a small waveform PNG.

**`get_export_download`** — Get an absolute signed download URL for an accessible ready Stitch frame, preview, or export.

**`get_ml_job`** — Read one ML job by id.

**`get_sound_events`** — List sound events for one video.

**`get_transcription_status`** — Read a transcription job's state, failure reason and available transcript coverage.

**`get_video_speech_tone`** — Window-aligned speech tone scores for a video.

**`inspect_censor_lexicon`** — Administrator only: inspect strong profanity, slurs, optional moderate and mild words, and custom entries.

**`inspect_transcript_word_timings`** — Read stored cues and word start/end times for every transcript language on one archived video.

**`list_ingest_jobs`** — List ingest and asset jobs, newest first.

**`list_ml_jobs`** — Show the ML queue.

**`ml_runtime_health`** — Show per-kind inference cooldown, failure count, and last error.

**`rediarize`** — Queue speaker detection again for one archived video.

**`redo_audio`** — Queue replacement sound events, then speaker detection, retaining the last successful results until replacement succeeds.

**`redo_context`** — Delete one video's context chapters and queue them again when the transcript already covers the file.

**`redo_transcript`** — Delete one video's saved transcript and the chapters built from it, remove its caption files, and queue captions from the start.

**`redo_transcript_range`** — Re-transcribe one range and splice it into the saved transcript.

**`release_parked_ml_jobs`** — Move claimable sweep rows at priority 200 or higher (queued, retry_wait, waiting_model, waiting_assets) to priority 160.

**`repair_transcript_words`** — Report spoken cues that need word timings for one archived video, or every such video when all is true (administrator only).

**`retry_ml_job`** — Requeue one failed, waiting, cancelled, or superseded ML job.

**`rollback_transcript_range`** — Restore a transcript snapshot taken before a range replacement or word alignment.

**`set_ml_job_priority`** — Reorder one claimable ML job.

**`update_censor_lexicon`** — Administrator only: add or remove curse-filter words.

## Clipping / agent connections

**`test_agent_connection`** — Confirm authenticated identity, scopes and connection.

`POST /api/v1/agent-connections/test_agent_connection`

Fields include `expected_revision`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preview`, `project_id`, `reason`, `video_id`.

## Clipping / clipping jobs

**`checkpoint_clipping_task`** — Renew task lease with checkpoint and expected_revision.

`POST /api/v1/clipping-jobs/checkpoint_clipping_task` · write

Fields include `checkpoint`, `expected_revision`, `job_id`, `operation_key`, `task_id`.

**`claim_clipping_task`** — Claim task_id in job_id with expected_revision.

`POST /api/v1/clipping-jobs/claim_clipping_task` · write

Fields include `expected_revision`, `job_id`, `operation_key`, `task_id`.

**`complete_clipping_job`** — Reconcile deliverables and close a reviewed job at expected_revision.

`POST /api/v1/clipping-jobs/complete_clipping_job` · write

Fields include `checkpoint`, `expected_revision`, `formats`, `instructions`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preset`, `preview`, `project_id`, `project_ids`, `reason`, `refresh_profile`, `show_id`, `status`, `task_id`, `title`, `values`, `video_id`, `video_ids`.

**`complete_clipping_task`** — Finish a claimed task with evidence in checkpoint.

`POST /api/v1/clipping-jobs/complete_clipping_task` · write

Fields include `checkpoint`, `expected_revision`, `job_id`, `operation_key`, `task_id`.

**`create_clipping_job`** — Start a manual assignment with video_ids, title, formats, instructions and optional values or project_ids.

`POST /api/v1/clipping-jobs/create_clipping_job` · write

Fields include `checkpoint`, `expected_revision`, `formats`, `instructions`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preset`, `preview`, `project_id`, `project_ids`, `reason`, `refresh_profile`, `show_id`, `status`, `task_id`, `title`, `values`, `video_id`, `video_ids`.

**`get_clipping_job`** — Read job_id, snapshot, sources, tasks, candidates, deliverables and progress.

`POST /api/v1/clipping-jobs/get_clipping_job`

Fields include `job_id`, `limit`, `offset`, `options`.

**`get_clipping_job_tasks`** — List tasks, leases and saved work for job_id.

`POST /api/v1/clipping-jobs/get_clipping_job_tasks`

Fields include `job_id`.

**`list_clipping_jobs`** — List your jobs, optionally filter by video_id.

`POST /api/v1/clipping-jobs/list_clipping_jobs`

Fields include `checkpoint`, `expected_revision`, `formats`, `instructions`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preset`, `preview`, `project_id`, `project_ids`, `reason`, `refresh_profile`, `show_id`, `status`, `task_id`, `title`, `values`, `video_id`, `video_ids`.

**`update_clipping_job`** — Change assignment status, attach project_ids or preview and apply refresh_profile with expected_revision.

`POST /api/v1/clipping-jobs/update_clipping_job` · write

Fields include `checkpoint`, `expected_revision`, `formats`, `instructions`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preset`, `preview`, `project_id`, `project_ids`, `reason`, `refresh_profile`, `show_id`, `status`, `task_id`, `title`, `values`, `video_id`, `video_ids`.

## Clipping / clipping profiles

**`get_clipping_profile`** — Resolve preferences and origins from video_id, creator_id, show_id, channel_id or job_id.

`POST /api/v1/clipping-profiles/get_clipping_profile`

Fields include `channel_id`, `creator_id`, `expected_revision`, `feedback_id`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preset`, `preview`, `project_id`, `reason`, `refresh_profile`, `restore_revision`, `scope`, `show_id`, `target`, `values`, `video_id`, `wiki_slug`.

**`get_profile_history`** — List revisions for a scope and target.

`POST /api/v1/clipping-profiles/get_profile_history`

Fields include `channel_id`, `creator_id`, `expected_revision`, `feedback_id`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preset`, `preview`, `project_id`, `reason`, `refresh_profile`, `restore_revision`, `scope`, `show_id`, `target`, `values`, `video_id`, `wiki_slug`.

**`list_clipping_profiles`** — List latest preferences and presets.

`POST /api/v1/clipping-profiles/list_clipping_profiles`

Fields include `channel_id`, `creator_id`, `expected_revision`, `feedback_id`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preset`, `preview`, `project_id`, `reason`, `refresh_profile`, `restore_revision`, `scope`, `show_id`, `target`, `values`, `video_id`, `wiki_slug`.

**`propose_profile_change`** — Propose values and reason for scope and target. wiki_slug attaches current source provenance.

`POST /api/v1/clipping-profiles/propose_profile_change` · write

Fields include `channel_id`, `creator_id`, `expected_revision`, `feedback_id`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preset`, `preview`, `project_id`, `reason`, `refresh_profile`, `restore_revision`, `scope`, `show_id`, `target`, `values`, `video_id`, `wiki_slug`.

**`restore_profile_revision`** — Restore restore_revision as a new revision with expected_revision.

`POST /api/v1/clipping-profiles/restore_profile_revision` · write

Fields include `channel_id`, `creator_id`, `expected_revision`, `feedback_id`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preset`, `preview`, `project_id`, `reason`, `refresh_profile`, `restore_revision`, `scope`, `show_id`, `target`, `values`, `video_id`, `wiki_slug`.

**`update_clipping_profile`** — Save scope, target, expected_revision and values. Optional feedback_id, preset or preview.

`POST /api/v1/clipping-profiles/update_clipping_profile` · write

Fields include `channel_id`, `creator_id`, `expected_revision`, `feedback_id`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preset`, `preview`, `project_id`, `reason`, `refresh_profile`, `restore_revision`, `scope`, `show_id`, `target`, `values`, `video_id`, `wiki_slug`.

## Clipping / editorial candidates

**`create_project_from_candidate`** — Assemble a selected candidate at expected_revision. Supply options.layout for Shorts.

`POST /api/v1/editorial-candidates/create_project_from_candidate` · write

Fields include `candidate_id`, `expected_revision`, `job_id`, `operation_key`, `options`.

**`get_editorial_candidate`** — Get candidate_id under job_id.

`POST /api/v1/editorial-candidates/get_editorial_candidate`

Fields include `candidate_id`, `job_id`.

**`list_editorial_candidates`** — List selections and rejected moments by job_id.

`POST /api/v1/editorial-candidates/list_editorial_candidates`

Fields include `job_id`, `limit`, `offset`.

**`save_clip_candidates`** — Record a job_id and candidates with title, format, evidence and source ranges in microseconds.

`POST /api/v1/editorial-candidates/save_clip_candidates` · write

Fields include `candidates`, `job_id`, `operation_key`.

**`update_editorial_candidate`** — Replace candidate_id with one candidates entry at expected_revision, retaining source evidence.

`POST /api/v1/editorial-candidates/update_editorial_candidate` · write

Fields include `candidate_id`, `candidates`, `expected_revision`, `job_id`, `operation_key`.

## Clipping / editorial feedback

**`get_approved_examples`** — List approved editing examples and packaging.

`POST /api/v1/editorial-feedback/get_approved_examples`

Fields include `categories`, `expected_note_version`, `expected_revision`, `feedback_id`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preview`, `project_id`, `reason`, `scope`, `video_id`.

**`get_editorial_feedback`** — Get categorized notes, proposals and responses, optionally for project_id or job_id.

`POST /api/v1/editorial-feedback/get_editorial_feedback`

Fields include `categories`, `expected_note_version`, `expected_revision`, `feedback_id`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preview`, `project_id`, `reason`, `scope`, `video_id`.

**`get_pending_revisions`** — List editable projects awaiting a response.

`POST /api/v1/editorial-feedback/get_pending_revisions`

Fields include `categories`, `expected_note_version`, `expected_revision`, `feedback_id`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preview`, `project_id`, `reason`, `scope`, `video_id`.

**`respond_to_revision`** — Resubmit project_id with reason, expected_revision and expected_note_version.

`POST /api/v1/editorial-feedback/respond_to_revision` · write

Fields include `categories`, `expected_note_version`, `expected_revision`, `feedback_id`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preview`, `project_id`, `reason`, `scope`, `video_id`.

**`return_for_revision`** — Human reviewers can return project_id with categories, scope, reason and expected_revision.

`POST /api/v1/editorial-feedback/return_for_revision` · write

Fields include `categories`, `expected_note_version`, `expected_revision`, `feedback_id`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preview`, `project_id`, `reason`, `scope`, `video_id`.

## Clipping / edits

**`cancel_project_preview`** — Stop a queued or running preview by project_id, task_id and expected_revision.

`POST /api/v1/edits/cancel_project_preview` · write

Fields include `at_us`, `expected_revision`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preview`, `project_id`, `ranges`, `reason`, `task_id`, `video_id`.

**`extend_stitch_project`** — Apply the previewed ranges at the same expected_revision with options.preview_hash from preview_edit_changes.

`POST /api/v1/edits/extend_stitch_project` · write

Fields include `at_us`, `expected_revision`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preview`, `project_id`, `ranges`, `reason`, `task_id`, `video_id`.

**`get_edit_context`** — Resolve project at_us to source evidence at expected_revision. Set options.skip_frame for timing alone.

`POST /api/v1/edits/get_edit_context`

Fields include `at_us`, `expected_revision`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preview`, `project_id`, `ranges`, `reason`, `task_id`, `video_id`.

**`get_project_preview`** — Read preview progress and playable samples for project_id and task_id. Omit task_id for the latest preview.

`POST /api/v1/edits/get_project_preview`

Fields include `at_us`, `expected_revision`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preview`, `project_id`, `ranges`, `reason`, `task_id`, `video_id`.

**`get_review_audio_batch`** — Queue mixed audio at joins and censor marks or ranges up to 4s. Pass project_id, expected_revision and optional job_id. Poll get_project_preview with task_id.

`POST /api/v1/edits/get_review_audio_batch` · write

Fields include `at_us`, `expected_revision`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preview`, `project_id`, `ranges`, `reason`, `task_id`, `video_id`.

**`preview_edit_changes`** — Preview extensions at expected_revision. Each range needs video_id, full source start_us and end_us, and its unique segment ID in role.

`POST /api/v1/edits/preview_edit_changes`

Fields include `at_us`, `expected_revision`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preview`, `project_id`, `ranges`, `reason`, `task_id`, `video_id`.

**`preview_project_contact_sheet`** — Queue representative frames from edited project_id at expected_revision. Optional job_id and ranges. Poll get_project_preview with task_id.

`POST /api/v1/edits/preview_project_contact_sheet` · write

Fields include `at_us`, `expected_revision`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preview`, `project_id`, `ranges`, `reason`, `task_id`, `video_id`.

## Clipping / episodes

**`compare_episode_coverage`** — Compare current episode coverage to compare_project_ids or earlier revisions keyed by project ID.

`POST /api/v1/episodes/compare_episode_coverage`

Fields include `compare_project_ids`, `expected_revision`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preview`, `project_id`, `project_ids`, `ranges`, `reason`, `revisions`, `video_id`.

**`get_coverage_gap_context`** — Read the first source interval in ranges. Transcript evidence covers up to the first 300 seconds. Request one interval per call.

`POST /api/v1/episodes/get_coverage_gap_context`

Fields include `compare_project_ids`, `expected_revision`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preview`, `project_id`, `project_ids`, `ranges`, `reason`, `revisions`, `video_id`.

**`get_episode_coverage`** — Measure unique edited video_id intervals by job_id or project_ids including gaps and repeats.

`POST /api/v1/episodes/get_episode_coverage`

Fields include `compare_project_ids`, `expected_revision`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preview`, `project_id`, `project_ids`, `ranges`, `reason`, `revisions`, `video_id`.

## Clipping / packaging

**`get_clipping_examples`** — Find comparable approved title and cover examples.

`POST /api/v1/packaging/get_clipping_examples`

Fields include `at_us`, `expected_revision`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preview`, `project_id`, `ranges`, `reason`, `title`, `video_id`.

**`get_thumbnail_candidates`** — Get source frames for project_id at expected_revision.

`POST /api/v1/packaging/get_thumbnail_candidates`

Fields include `at_us`, `expected_revision`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preview`, `project_id`, `ranges`, `reason`, `title`, `video_id`.

**`preview_title_cover_pair`** — Compare title and artwork at expected_revision with optional options.variant and options.thumbnail_id.

`POST /api/v1/packaging/preview_title_cover_pair`

Fields include `at_us`, `expected_revision`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preview`, `project_id`, `ranges`, `reason`, `title`, `video_id`.

**`select_project_packaging`** — Save title and rendered options.thumbnail_id at project expected_revision. Pass the thumbnail revision in options.rev and the intended slot in options.variant.

`POST /api/v1/packaging/select_project_packaging` · write

Fields include `at_us`, `expected_revision`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preview`, `project_id`, `ranges`, `reason`, `title`, `video_id`.

## Clipping / review batches

**`get_review_batch`** — Reconcile review status for job_id or project_ids and record validation checks.

`POST /api/v1/review-batches/get_review_batch`

Fields include `expected_revision`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preview`, `project_id`, `project_ids`, `reason`, `revisions`, `video_id`.

**`prepare_review_batch`** — Record validation checks for project_ids or job_id and return review eligibility without submitting.

`POST /api/v1/review-batches/prepare_review_batch`

Fields include `expected_revision`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preview`, `project_id`, `project_ids`, `reason`, `revisions`, `video_id`.

**`submit_review_batch`** — Submit eligible projects with revisions keyed by project ID.

`POST /api/v1/review-batches/submit_review_batch` · write

Fields include `expected_revision`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preview`, `project_id`, `project_ids`, `reason`, `revisions`, `video_id`.

## Clipping / setup

**`get_processing_readiness`** — Check installed models, readiness and optional video_id evidence.

`POST /api/v1/setup/get_processing_readiness`

Fields include `expected_revision`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preview`, `project_id`, `reason`, `video_id`.

**`get_rewind_capabilities`** — Inspect self-hosted workflow version, runtime and hardware.

`POST /api/v1/setup/get_rewind_capabilities`

Fields include `expected_revision`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preview`, `project_id`, `reason`, `video_id`.

## Clipping / validation

**`get_validation_evidence`** — Run a new check for project_id and return validation history and repair actions.

`POST /api/v1/validation/get_validation_evidence`

Fields include `expected_revision`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preview`, `project_id`, `reason`, `video_id`.

**`record_validation_evidence`** — Save an observation with project_id, expected_revision, reason and options. Include start_us, end_us, category (framing, rendered_audio, editorial_context, platform, monetization or rights) and status (reviewed, concern or human-only confirmed framing defect). For framing, optional subject_box {x,y,width,height,time_us,segment_id,pane} measures the normalized source rectangle at project time_us. Specify segment_id during transitions and the zero-based pane for multi-pane layouts. A measured collision is a concern until a person confirms it.

`POST /api/v1/validation/record_validation_evidence` · write

Fields include `expected_revision`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preview`, `project_id`, `reason`, `video_id`.

**`validate_clipping_job`** — Check job_id and record validation history for each attached deliverable.

`POST /api/v1/validation/validate_clipping_job`

Fields include `expected_revision`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preview`, `project_id`, `reason`, `video_id`.

**`validate_stitch_project`** — Check saved project_id, assets, media and framing and record the check in validation history.

`POST /api/v1/validation/validate_stitch_project`

Fields include `expected_revision`, `job_id`, `limit`, `offset`, `operation_key`, `options`, `preview`, `project_id`, `reason`, `video_id`.

## Creative productions and media previews

**`branding_apply`** — Append or replace an approved rendered end card on target Stitch project_id.

**`branding_inspect`** — Read the current asset_id and version with its production, approval, artwork, motion, guides, render, audio mode and separate cue.

**`branding_preview`** — Audition the selected version with sound once (up to 120 seconds), or request part cue, artwork, thumbnail or waveform.

**`branding_search`** — Search all visible Creative productions by name, cue code, tags or show.

**`creative_apply`** — Create or atomically revise a production, including media, characters, shots, writing, music, branding, tasks and comments.

**`creative_inspect`** — List creative productions, approval counts, prioritized work and the creative_run action catalog.

**`creative_run`** — Run a creative tool, including bounded media previews, sound analysis, reference sheets, generation, animatics and Stitch conversion.

## Finding episodes, passages and source media

**`discard`** — Record a required-reason discard.

**`find_clip_candidates`** — Find spoken moments for clipping.

**`find_loud_moments`** — Short amplitude spikes such as laughs, yells, or hits inside start/end, ranked against the local four-second level.

**`find_segments_by_person`** — Time ranges where a person speaks.

**`find_silences`** — List the quiet gaps the Cut editor snaps to.

**`find_unclipped_moments`** — Rank short or long source ranges for one video_id or channel by topic changes, laughs, audio peaks and speaker exchanges when available.

**`get_context_windows`** — List chapter Context Windows intersecting an optional video range.

**`get_index_status`** — Poll a caption-index job from index_url, index_channel_catalog, or index_creator_catalog.

**`get_related`** — Same-channel videos, clips, markers, neighbor channels, and other-channel context windows that share a canonical topic.

**`get_transcript`** — Return the cleaned transcript for a video, optionally a time range in seconds.

**`get_video`** — Get metadata, effective shows (explicit video links, or channel fallback), and clipping readiness for one workspace video by UUID, including transcript coverage percentage, upload_date, published_at, duration, and probe width, height, and fps when present.

**`get_video_assets`** — Read the derived media files for one video: status, queued_at, queue position, updated_at, and last_error, plus the probe container, codecs, and faststart.

**`get_video_contact_sheet`** — Inspect a numbered contact sheet across a video range, with up to 24 cells and per-cell timestamp provenance.

**`get_video_coverage`** — Map one recording in source seconds.

**`get_video_frames`** — Inspect 1–32 timestamped JPEG frames.

**`get_video_readiness`** — Status of transcript, optional audio_events, and diarize for one video, plus ready_for_clipping.

**`index_channel_catalog`** — Index or refresh the complete channel catalog, subtitles included.

**`index_channel_descriptions`** — Enqueue a metadata-only crawl of a channel (titles/descriptions, no media).

**`index_creator_catalog`** — Index or refresh every channel linked to a creator.

**`index_url`** — Index a video, playlist, or channel URL as titles + English captions without downloading media.

**`index_visual_range`** — Queue a video or range for visual indexing; dense=true adds one-second samples.

**`list_channel_catalog`** — Recent titles and truncated descriptions for a channel (UUID or uploader), including metadata-only rows.

**`list_channel_videos`** — Paginated videos for a channel.

**`list_clips`** — List clips for a video UUID.

**`list_discards`** — List durable discarded items for a source video, including reason, author, and time.

**`list_flagged_moments`** — Find moments viewers explicitly flagged in the Watch player, newest flags first.

**`list_markers`** — List markers for a video UUID.

**`list_new_videos`** — Videos whose file landed after since (RFC3339).

**`list_ready_episodes`** — Episodes that finished a successful download and complete word-timed transcription after since (RFC3339).

**`list_show_videos`** — List videos explicitly linked to a show plus channel-fallback videos when include_channel is true.

**`list_skip_sections`** — List manual skip ranges for one archived video.

**`list_storage`** — List per-channel storage use, clip activity, protection state, and recent cleanup progress or errors.

**`list_unclipped_backlog`** — List channel episodes with remaining usable footage, exact gaps and labeled blocks in source seconds.

**`remove_skip_section`** — Delete one skip range by zone_id from list_skip_sections.

**`resolve_uri`** — Resolve a rewind://video/{id} URI or video UUID to a citation.

**`search_channel`** — Search a creator's archive.

**`search_library`** — Search archived videos by title, uploader, tags, comments, transcripts, and context windows.

**`search_transcripts`** — Search cleaned video transcripts and return timestamped cue hits.

**`search_unclipped_topics`** — Find untouched compilation moments matching a topic across a channel.

**`search_visual_moments`** — Find timestamped images using CLIP text, an uploaded reference_id, or a frame_ref.

**`skip_section`** — Save a skip range for one archived video.

**`snap_cut`** — Move one cut time onto the nearest Cut silence marker or the end of a speaker turn, within max_shift seconds (default 1, the editor reach).

**`suggest_clip_boundaries`** — Suggest three silence-aware, frame-snapped candidates for each proposed edge.

**`suggest_show_segments`** — Segment a long show from transcript cues and silence when context windows are missing.

**`undiscard`** — Restore a discarded item.

**`visual_index_status`** — Show visual indexing progress, including missing-asset errors.

## Models and processing

**`assign_processing_model`** — Assign a tested model to a task. External assistant requires explicit options.allow_external.

`POST /api/v1/models/assign_processing_model` · write

Fields include `expected_revision`, `model`, `operation_key`, `options`, `role`.

**`benchmark_model`** — Queue compatibility, performance or editorial inference checks. Optional owned video_id stays local.

`POST /api/v1/models/benchmark_model` · write

Fields include `level`, `model`, `operation_key`, `options`, `video_id`.

**`browse_model_catalog`** — Browse curated and locally installed models by task.

`POST /api/v1/models/browse_model_catalog`

Fields include `limit`, `offset`, `role`.

**`cancel_model_benchmark`** — Cancel a queued or active benchmark by its download_id.

`POST /api/v1/models/cancel_model_benchmark` · write

Fields include `download_id`, `operation_key`.

**`cancel_model_download`** — Cancel a transfer without removing installed weights.

`POST /api/v1/models/cancel_model_download` · write

Fields include `download_id`, `model`, `operation_key`.

**`compare_models`** — Compare measured results. Optional options.models selects model IDs.

`POST /api/v1/models/compare_models`

Fields include `model`, `options`.

**`consult_processing_model`** — Ask the local writing, discovery, review, judgment or thumbnail model for advice with options.prompt and optional images.

`POST /api/v1/models/consult_processing_model` · write

Fields include `operation_key`, `options`, `role`.

**`estimate_model_resources`** — Estimate disk, working memory and context budget with optional preference overrides.

`POST /api/v1/models/estimate_model_resources`

Fields include `model`, `preferences`.

**`get_model_details`** — Inspect a model, license, compatibility and tests.

`POST /api/v1/models/get_model_details`

Fields include `model`.

**`get_model_downloads`** — Inspect the persistent download queue and history.

`POST /api/v1/models/get_model_downloads`

Fields include ``.

**`get_model_recommendations`** — Compare locally compatible choices for a role and optional preference overrides.

`POST /api/v1/models/get_model_recommendations`

Fields include `preferences`, `role`.

**`get_model_resource_usage`** — Read worker resources, active inference counts and current blocking reasons.

`POST /api/v1/models/get_model_resource_usage`

Fields include ``.

**`get_model_workspace`** — Inspect processing hardware, tasks, download progress, tests and effective defaults.

`POST /api/v1/models/get_model_workspace`

Fields include ``.

**`get_processing_schedule`** — Read the processing schedule and its current status.

`POST /api/v1/models/get_processing_schedule`

Fields include ``.

**`import_model`** — Import GGUF weights under the worker import folder with options.source and accept_license.

`POST /api/v1/models/import_model` · write

Fields include `model`, `operation_key`, `options`.

**`install_model`** — Queue model installation after options.accept_license. Custom GGUF requires options.repo and quant.

`POST /api/v1/models/install_model` · write

Fields include `model`, `operation_key`, `options`.

**`load_model`** — Load an installed model into the runtime.

`POST /api/v1/models/load_model` · write

Fields include `model`, `operation_key`.

**`pause_model_download`** — Pause an active download.

`POST /api/v1/models/pause_model_download` · write

Fields include `download_id`, `model`, `operation_key`.

**`plan_model_download`** — Resolve exact GGUF files, hashes, license and free space before downloading.

`POST /api/v1/models/plan_model_download`

Fields include `model`, `options`.

**`prioritize_model_download`** — Change GGUF options.priority or options.start_at.

`POST /api/v1/models/prioritize_model_download` · write

Fields include `download_id`, `model`, `operation_key`, `options`.

**`remove_model`** — Remove unassigned and inactive weights.

`POST /api/v1/models/remove_model` · write

Fields include `model`, `operation_key`.

**`repair_model_download`** — Verify and recover missing or damaged GGUF files.

`POST /api/v1/models/repair_model_download` · write

Fields include `download_id`, `model`, `operation_key`, `options`.

**`resume_model_download`** — Resume a paused or interrupted transfer.

`POST /api/v1/models/resume_model_download` · write

Fields include `download_id`, `model`, `operation_key`.

**`rollback_model`** — Restore an installed GGUF revision using options.revision.

`POST /api/v1/models/rollback_model` · write

Fields include `model`, `operation_key`, `options`.

**`scan_processing_hardware`** — Scan the inference worker and record a hardware snapshot and storage sample.

`POST /api/v1/models/scan_processing_hardware` · write

Fields include `operation_key`.

**`test_model`** — Run a real compatibility check for an installed model.

`POST /api/v1/models/test_model` · write

Fields include `level`, `model`, `operation_key`, `options`.

**`unload_model`** — Release an idle resident model.

`POST /api/v1/models/unload_model` · write

Fields include `model`, `operation_key`.

**`update_processing_preferences`** — Save processing quality, tasks, schedule, resource reserve, fallback and tuning.

`POST /api/v1/models/update_processing_preferences` · write

Fields include `expected_revision`, `operation_key`, `preferences`.

## People, shows, moments and topic timelines

**`accept_creator_suggestion`** — Open an exact suggestion in the Creators review editor.

**`add_alias`** — Add an alias or update its offensive flag.

**`add_creator_channels`** — Add channels to a creator.

**`analyze_channel`** — Public-data decline analysis for one channel (UUID or uploader name): views/day, cadence, format mix, engagement vs historical baseline, plus harvested edges.

**`analyze_creator`** — Public-data decline analysis for a creator's archived videos.

**`compare_channels`** — Side-by-side decline analysis of two channels (UUID or uploader names).

**`create_creator`** — Create a creator group from zero or more existing channel_ids and matching expected_channels snapshots.

**`create_moment`** — Tag an episode range with people and topics.

**`create_person`** — Create a person by name, or link the one creator page that already matches.

**`delete_show_theme`** — Delete a show theme by key.

**`dismiss_creator_suggestion`** — Dismiss an exact candidate only if candidate_key and all expected channel snapshots are still current.

**`dissolve_creator`** — Dissolve a creator after validating the complete expected channel membership snapshots.

**`distill_topic_to_wiki`** — Write a draft wiki page for a topic.

**`enqueue_speaker_turns`** — Queue speaker diarization for one archived video by the existing diarize enqueue (kind diarize).

**`enqueue_speakers`** — Queue speaker detection for one archived video, even when turns are already saved.

**`enroll_voiceprint`** — Enroll one person's resemblyzer voice profile from one diarized speaker on one video.

**`get_channel`** — Get one channel by UUID or uploader name, including stats, creator, and harvested outlink/mention edges.

**`get_creator`** — Get a creator and their linked channels.

**`get_person`** — Get one person by id or name.

**`get_show_cast`** — Hosts, co-hosts, guests, and subjects on a show from person_shows, with person id, name, aliases, and wiki_slug.

**`get_show_theme`** — Read a show theme.

**`get_speaker_reel`** — Pick a read-only reel of spoken snippets for one speaker on one video.

**`get_speaker_turns`** — List diarized speaker turns for one video.

**`get_timeline`** — Moments for one topic or one person, oldest first, plus related topics.

**`link_channel_to_creator`** — Move an existing channel into a creator using its expected channel snapshot and target_updated_at read from get_creator.

**`link_moment`** — Add or remove people and topics on an existing moment.

**`link_person`** — Link a person to a creator wiki slug and/or a home creator_id.

**`link_person_show`** — Give a person one role on a show: host, co-host, guest, or subject.

**`link_show_videos_by_title`** — Preview or link unassigned videos from one workspace channel whose titles match a Go regular expression.

**`link_speaker_person`** — Store a person on one video's speaker label.

**`link_video_show`** — Link a video to an explicit show, with optional episode metadata and source/confidence.

**`list_channels`** — List archived channels (uploaders), optionally filtered by name.

**`list_creator_speakers`** — List speaker name tags for one creator across videos so a host can be lined up from night to night.

**`list_creator_suggestions`** — Exact cross-platform creator candidates among existing channels; review them in Creators before combining.

**`list_creators`** — List creators, optionally filtered by name.

**`list_people`** — List people.

**`list_show_notes`** — List collaborative show notes available to the token's owning user.

**`list_show_themes`** — List show themes.

**`list_speaker_tags`** — List stored speaker name tags for one video: speaker label, person, creator, and confidence.

**`list_topic_tags`** — List context-window topic tags.

**`list_topic_windows`** — List playable context windows bound to a canonical topic (slug or search query).

**`list_voiceprints`** — List resemblyzer voice profiles, optionally filtered by person_id.

**`merge_people`** — Merge one person into another by from_person_id and into_person_id.

**`merge_speakers`** — Merge two speaker labels on one video.

**`relabel_speakers`** — Score one diarization speaker on one video against enrolled resemblyzer voice profiles.

**`remove_alias`** — Remove one stored alias.

**`remove_creator_channels`** — Remove channels from a creator, leaving them unassigned.

**`rename_creator`** — Rename a creator group using expected_updated_at read from get_creator.

**`save_show_theme`** — Save a show theme.

**`search_moments`** — Full-text moment search with person, topic, show, and date filters.

**`search_people`** — Resolve a name to a person id before tagging.

**`search_topics`** — Find an existing arc before creating a new one.

**`separate_channels`** — Separate existing channels using expected current snapshots.

**`split_by_speaker`** — Who spoke between start and end on one video.

**`tag_person`** — Store the name a person gives for one current speaker label on one video.

**`unlink_channel`** — Separate channels using their expected current channel snapshots.

**`unlink_person_show`** — Remove one role from a person on a show.

**`unlink_speaker_person`** — Remove one video's speaker-to-person mapping and any derived identity proposal for that label.

**`unlink_video_show`** — Remove one explicit video/show link.

**`update_creator_analysis`** — Administrator only: set auto_analyze, priority (1-1000, lower runs first), and analyses (transcribe, audio_events, diarize) on one creator.

**`update_person`** — Change a person's name and/or add aliases.

**`upsert_person`** — Create a person or match an existing one by name or alias.

**`upsert_topic`** — Create or update a storyline.

**`wiki_moment_keep`** — Mark topic moments as kept so a weak-match flag stays hidden.

**`wiki_moment_move`** — Rebind topic moments onto another topic.

## Review, scheduling and publication

**`ack_feedback`** — Mark a feedback thread seen.

**`add_youtube_video_to_playlist`** — Administrator only: manage videos and playlists using a connected YouTube account.

**`assign_project_to_slot`** — Plan an approved project (review status upload) at a publish time.

**`authorize_youtube_upload_recovery`** — Authorize one recovery attempt for an accessible project's newest ready export.

**`batch_export`** — Queue exports for up to 20 owned Stitch projects.

**`claim_flag`** — Claim an open flag so another agent does not take it.

**`confirm_series`** — Confirm or reject a proposed series.

**`create_feedback`** — Comment on an item, slot, day, occurrence, or series.

**`create_flag`** — Flag an item, occurrence, or series that needs to move.

**`create_series`** — Create a series.

**`create_youtube_playlist`** — Administrator only: manage videos and playlists using a connected YouTube account.

**`deactivate_youtube_account`** — Administrator only: deactivate one YouTube account and clear its stored tokens.

**`delete_youtube_video`** — Administrator only: permanently deletes a YouTube video from the selected connected account.

**`dismiss_flag`** — Close a flag without moving the item.

**`dismiss_osint_flag`** — Dismiss an open OSINT flag.

**`edit_occurrence`** — Change one occurrence time or override fields.

**`fill_occurrence`** — Assign an approved project to an occurrence and copy series templates onto empty project fields.

**`find_open_slots`** — Next free publish slots.

**`get_activity`** — Append-only log of calendar, flag, lock, feedback, and series writes.

**`get_cadence_rules`** — Cadence rules for a publish channel: short intervals and long fixed times.

**`get_calendar`** — Scheduled, published, and planned items for one publish channel between from and to (RFC3339).

**`get_calendar_flags`** — Needs-to-move flags.

**`get_campaign`** — Get one campaign by UUID with member counts and evidence.

**`get_collab_feed`** — Flags, feedback, displacements, and locks addressed to agents since since_cursor.

**`get_project_feedback`** — Get accessible project retry requests and recent thumbnail history for project_id.

**`get_series`** — One series and its occurrences.

**`get_series_needs`** — Open occurrences that still need a project.

**`get_upload_quota`** — Uploads used today, when the daily limit was hit, when it resets (about 02:00 America/Chicago), and can_upload.

**`get_youtube_analytics`** — Administrator only: read private analytics for the selected authenticated account's own YouTube channel (channel==MINE).

**`get_youtube_video_metadata`** — Read live owner metadata from YouTube including private and scheduled uploads (administrator, mcp:read).

**`list_campaigns`** — List detected campaigns (copypaste/raid).

**`list_feedback`** — Feedback threads on an item, slot, day, occurrence, or series.

**`list_not_uploaded`** — List finished clip and Stitch exports visible to you that do not have a confirmed YouTube upload.

**`list_retry_requests`** — List retry requests visible in an accessible project, optionally filtered with author_bot=me.

**`list_series`** — Series on a publish channel with status, rules, templates, the next occurrence, and how many are open in the next 7 days.

**`list_series_candidates`** — Approved projects that match one occurrence, highest score first.

**`list_unscheduled_approved`** — List unscheduled projects whose current cut and selected rendered cover revision are both approved.

**`list_youtube_comments`** — Administrator only: list recent comments on a YouTube video the connected account owns.

**`list_youtube_playlists`** — Administrator only: manage videos and playlists using a connected YouTube account.

**`post_youtube_comment`** — Administrator only: post a top-level comment on a YouTube video the connected account owns.

**`publish_export_to_youtube`** — Upload a ready stitch export or clip export that you own or can edit.

**`reply_feedback`** — Add a threaded reply to a feedback note.

**`reply_youtube_comment`** — Administrator only: reply to a comment on a YouTube video the connected account owns.

**`reschedule_item`** — Move a planned, unpublished calendar item.

**`resolve_feedback`** — Resolve a feedback thread.

**`resolve_flag`** — Move the flagged item and close the flag.

**`resolve_retry_request`** — Resolve an accessible retry request as redone or declined.

**`set_cadence_rules`** — Replace cadence rules for a publish channel.

**`set_item_lock`** — Set or clear a human lock on a calendar item.

**`set_project_youtube_id`** — Set or clear youtube_video_id on an owned stitch project.

**`set_related_video`** — Prepare a Shorts related-video edit for Studio without applying it (administrator, mcp:read).

**`set_series_lock`** — Lock or unlock a series so agents cannot change its rules or fill its occurrences.

**`set_series_state`** — Pause, resume, or end a series.

**`set_slot_lock`** — Reserve or release a publish window.

**`set_youtube_credentials`** — Administrator only: store a YouTube OAuth client id, client secret, and refresh token for publish_export_to_youtube.

**`skip_occurrence`** — Skip one occurrence.

**`unassign_item`** — Release a planned calendar item so its slot is open again.

**`unfill_occurrence`** — Remove a project from an occurrence before it is uploaded.

**`update_series`** — Change series rules.

**`update_youtube_video`** — Administrator only: update a live YouTube video's title, description, tags, or category.

**`update_youtube_video_visibility`** — Change a YouTube video's visibility to private, unlisted, public, or scheduled.

**`youtube_connect_url`** — Administrator only: return the signed-in admin browser URL to connect or reconnect a YouTube account.

**`youtube_credential_status`** — Administrator only: check live YouTube token and channel status for each account.

## Wiki, show notes and shared work

**`add_show_note_comment`** — Add a Yjs-anchored review comment using a revision and 1-based Markdown range.

**`get_show_note`** — Read a show note's Markdown, revision, parsed references, review items, and room cursor.

**`join_show_note_room`** — Join a show-note room as an external agent and receive a renewable presence lease.

**`leave_show_note_room`** — Release an agent presence lease.

**`post_show_note_message`** — Post a chronological room message as the connected agent.

**`propose_show_note_patch`** — Propose, but do not approve, a validated single-document unified diff.

**`wait_show_note_events`** — Wait up to 30 seconds for room events and renew the agent presence lease.

**`wiki_bulk_status`** — Hide, archive, or restore vault pages by slug list or by the same filter as wiki_list.

**`wiki_delete`** — Archive one vault page.

**`wiki_diff`** — Unified diff between two vault page revisions.

**`wiki_get`** — Get one vault page by tree+slug, or creator home via creator_id.

**`wiki_history`** — List vault page revisions newest first (summary, actor, truncated diff).

**`wiki_list`** — List vault pages with status, moment counts, and title search.

**`wiki_pages_for`** — List vault pages attached to a creator_id and/or channel_id.

**`wiki_put`** — Create or update a vault page with optimistic concurrency.

**`wiki_restore`** — Restore one archived vault page.

**`wiki_search`** — Full-text search vault pages.

<!-- Registered input schema digest fc232a8275a9187eec168d544871bbc513d740fde702dbc632238c14b797953c -->
