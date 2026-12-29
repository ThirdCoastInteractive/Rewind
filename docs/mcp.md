# Connect an agent to Rewind

Use an agent that can connect to an MCP server over **Streamable HTTP** with a bearer token. For a local installation, the easiest option is an agent that runs on the same computer as Rewind. You can keep using the browser on its own.

## Connect once

1. Sign in to Rewind. Choose **Connect an agent** on Home, or go to **Settings → Connections**. Stop sharing your screen before creating a token.
2. In your agent's settings, add an MCP server named **Rewind**. Choose **Streamable HTTP**. Use **Copy address** in Rewind and paste it into the server URL field.
3. In Rewind, name the token after your agent and click **Create token**. Choose read access for research or editing access for authorized changes. Reserve `clipping:profiles:write` for a trusted administrator's editing agent that may change lasting preferences.
4. Choose **Copy token** and paste it into the agent's bearer token field. If your agent asks for a header instead, use `Authorization` and enter `Bearer ` followed by the token. If it accepts a JSON configuration with `mcpServers`, **Copy configuration** includes both the address and secret. Merge it with your other connections.
5. Save the connection and enable Rewind in the agent. Keep Docker Desktop running. Ask that client to call `test_agent_connection` and check the returned identity and permissions. Confirm recent activity for the intended credential in Rewind.

Keep the token and configuration private. Never paste either into a chat, shared document or project repository. Rewind displays the token once. If you lose it or show it on stream, choose **Revoke** beside its name and create a new one.

### Codex

In Codex settings, add a Streamable HTTP MCP server using the copied address. Follow [Codex MCP configuration](https://developers.openai.com/codex/mcp/) for your client. For file-based configuration use the private user configuration `~/.codex/config.toml` and supply the token to the client through the named environment variable. Replace the example address with the one from Rewind. Keep the secret out of the configuration file.

```toml
[mcp_servers.rewind]
url = "http://localhost:8080/mcp"
bearer_token_env_var = "REWIND_MCP_TOKEN"
```

Restart the client after setting the variable privately. If the connection fails, confirm that the client inherited the variable without printing its value. Revoke an old token after verifying a replacement.

## Try it

> List my three latest videos in Rewind without changing anything.

An empty library is a valid result. [Add a recording](getting-started.md#archive-your-first-video), then try this when its transcript is ready.

> Find three moments from my latest recording that would make good clips. Give me the timestamps and explain the hook. Wait for me to choose before editing.

> Turn the second moment into a draft Short. Keep the setup, commentary and payoff. Send me a review link and leave it unpublished.

If the agent cannot reach Rewind, open the address from the setup window in your browser and check that the server address in the agent ends in `/mcp`. A cloud-only agent cannot reach your computer through its own `localhost`. Use a client that runs locally. If access is denied, check that the token is active and that the bearer prefix appears only once in the authorization header.

## Manual configuration

If you are using a version without copy buttons, take the address from the browser, keep its port and replace the path with `/mcp`. The example below uses the default port. Replace the placeholder only in the agent's private settings.

```json
{
  "mcpServers": {
    "rewind": {
      "url": "http://localhost:8080/mcp",
      "headers": {
        "Authorization": "Bearer rw_YOUR_SECRET"
      }
    }
  }
}
```

## Clipping workflows

Ask the agent to use `get_clipping_workflow` for landscape edits and `get_shortform_workflow` for Shorts. These return the current guide and show format when available. See [Clipping workflows](clipping.md).

For a backlog, filter `list_channel_videos` or `list_new_videos` by `ready_to_clip=true`. This requires a playable recording, the creator's required analyses, complete word timings, context coverage and face data. Rows include `transcript_status`, `word_timings_complete`, `context_windows_ready` and `face_data_available`. The existing `ready_for_clipping` flag still uses creator and transcript coverage rules. Counts describe the source library before the live readiness filter.

For parallel work, call `claim_range` with `video_id`, `start`, `end`, `owner` and `ttl`. Use source seconds, an exclusive end and a lifetime of 1–86400 seconds. If `claimed` is false, another worker holds overlapping footage. Choose another range or wait for `expires_at`. If true, pass the returned `claim_id` to `create_clip` or include it on each reserved range in `create_teaser` or `save_clip_candidates`. Assemble before expiry using the same credentials. A claim coordinates active edits and does not grant review or publishing permission.

Clipping assignments, projects and exports report `created_by` for editorial attribution. Existing records with no known editor report `unknown`. Account ownership still controls access.

## Agent skills

The connection works without installing any skills. If your agent reads project skills, open the extracted Rewind folder in the agent to use the seven included workflows under `.agents/skills/`. They use Rewind MCP.

- [rewind-setup](../.agents/skills/rewind-setup/SKILL.md) guides installation, models, connections and recovery.
- [rewind-clip](../.agents/skills/rewind-clip/SKILL.md) coordinates assignments, candidates and saved edits. Start with `get_clipping_workflow`.
- [rewind-longform](../.agents/skills/rewind-longform/SKILL.md) compares finished projects and cuts or extends complete stories while preserving chapters and mutes.
- [rewind-youtube-review](../.agents/skills/rewind-youtube-review/SKILL.md) checks speech, visible text and packaging for policy, monetization and rights concerns.
- `rewind-shortform` cuts Shorts, TikToks, Reels, and portrait teasers. Start with `get_shortform_workflow`.
- [rewind-review](../.agents/skills/rewind-review/SKILL.md) validates batches, resolves feedback and handles preference proposals.
- `rewind-timeline-and-calendar` traces stories across episodes and helps schedule approved projects.

The skills share guides to [audio review](../.agents/skills/rewind-clip/references/audio-review.md), [episode coverage](../.agents/skills/rewind-longform/references/episode-coverage.md) and [titles and covers](../.agents/skills/rewind-clip/references/titles-and-covers.md). Use assignment instructions and the resolved profile for editing targets. Current show pages provide context. See the [tool finder](../.agents/skills/rewind-clip/references/mcp-tools.md) and [migration guide](editorial-migration.md) for the versioned workflow.

## Archive OSINT desk

This is an observe-and-flag desk over **public posts already in the archive**, not a live community product. Commenters are keyed by `(source, author_id)`. Style matches are hypotheses. Tools do not moderate, enforce, or identify real-world persons. Start with `get_osint_workflow`.

## Tools (read)

- `search_library` — title, uploader, tags, comments, transcripts, context windows. Optional `creator_id`, `channel_id`, `sources` (OR filter; “talked about” = `transcript` + `context_windows`), `limit` (default 25), `include_catalog` (default true)
- `search_transcripts` — timestamped cue hits with ±30s default context (`context_seconds` default 60). Nearby hits in the same Context Window collapse into one candidate. Optional `creator_id`, `channel_id`, `limit` (default 25)
- `get_transcript` — cleaned text / cues, optional time range. Each cue also has `speaker_id` and `person` from the diarized turn at the cue midpoint. `reliable_speakers` defaults to false; when true, cues that fail the reliable-name rule are omitted
- `get_video` — metadata
- `get_context_windows` — chapter Context Windows intersecting an optional video range
- `list_ml_jobs` — ML queue. Short videos, up to 90 minutes, are claimed before medium ones up to 4 hours, then long ones of the same kind. Lower priority numbers run first inside a lane. Parked sweep work is priority 200 or higher. Visual index is off and is not claimed.
- `get_video_frames` — inspect 1–8 timestamped JPEGs (preview = seek sprites, detail = archived frame). Inspect images before describing them
- `get_video_contact_sheet` — numbered contact sheet over a range (max 24 cells)
- `search_visual_moments` — CLIP similarities for text, an uploaded `reference_id`, or a `frame_ref`. Scores are similarities, not probabilities; call `get_video_frames` before drawing conclusions
- `visual_index_status` — visual indexing progress and missing-asset errors
- `ml_runtime_health` — per-kind inference cooldown and last error
- `get_related` — same-channel videos, clips, markers, neighbor channels, and other-channel windows sharing a canonical topic
- `list_topic_windows` — playable context windows bound to a topic slug or query (cross-channel; inferred from context windows)
- `wiki_search` — full-text search of vault pages. `query` is the search text; `q` is an alias. If both are set they must match after trim. Optional `tree` and `creator_id`. Archived pages are omitted.
- `wiki_list` — list vault pages with status, moment counts, and title search. `query` is a case-insensitive title contains; `q` is an alias. If both are set they must match after trim. Read-only. Archived pages are omitted. `has_more` is false and `next_cursor` is null when the page is finished.
- `wiki_get`, `wiki_history`, and `wiki_diff` — read one live page. An archived page is an error, and the body, revisions, and diff are not returned.
- `library_stats`
- `resolve_uri` — `rewind://video/{id}`
- `list_channels` / `get_channel` — channel stats, creator, harvested outlink/mention edges
- `list_channel_videos` — paginated titles with `media=file|metadata`
- `list_channel_catalog` — recent titles and truncated descriptions (including metadata-only rows)
- `get_channel_neighborhood` — 1-hop in/out (including unresolved URLs)
- `analyze_channel` — views/day, cadence, format mix, engagement vs historical baseline, plus harvested comment engagement (organic vs raid/copypaste/sock-suspect)
- `get_channel_comment_engagement` — comments per 1k views with organic vs campaign/sock-suspect split; observations, not proof
- `compare_channels` — side-by-side analyze of two uploaders
- `analyze_follows` — same report across enabled follows, dying first
- `list_creators` / `get_creator` / `analyze_creator`
- `list_creator_suggestions` — pending Accept/Dismiss nominations
- `get_channel_graph` — full graph dump (prefer neighborhood for one channel)
- `suggest_channel_links`
- `search_comments` — one video, one uploader, or the library
- `get_osint_workflow` — archive OSINT desk rules and tool sequence (observe/flag only)
- `search_commenters` — commenter search; optional `watchlisted` / `flagged`; empty query returns `[]`
- `get_commenter` — dossier JSON (identity, scores, flags, campaigns, style neighbors, evidence URIs); not a citation
- `list_commenter_comments` — paginated `kind=comment` citations for one commenter
- `list_osint_flags` — optional `kind`; open-only by default
- `list_campaigns` / `get_campaign`
- `get_video_comment_tone` — per-video rollup + up to 10 sample scored comments
- `get_video_speech_tone` — window-aligned speech scores
- `list_skip_sections` — manual skip ranges for one video (`id`, `start`, `end`, clocks). Transcription, chapters, speakers, sound events, visual search, and faces leave each range alone. The video file stays. Read-only.
- `list_show_notes` / `get_show_note` — collaborative Markdown, revision, parsed references, reviews, and room cursor
- `suggest_show_segments` — transcript-only cold open and chapters; excludes one leading intro package

## Tools (write)

Require `mcp:write`. Tokens minted in Settings currently include both `mcp:read` and `mcp:write`.

- `index_url` — index a video, playlist, or channel URL as titles + English captions without downloading media. YouTube and Rumble channel tabs are supported
- `get_index_status` — poll a caption-index job from `index_url`, `index_channel_catalog`, or `index_creator_catalog`
- `index_channel_catalog` — index or refresh a complete channel catalog (subtitles included)
- `index_creator_catalog` — index or refresh every channel linked to a creator
- `repair_transcript_words` — pass `video_id` or `all: true`. `dry_run` defaults to true and returns per-video counts and job ids. Does not subtract cue offsets. Requires `mcp:write` when `dry_run` is false.
- `check_transcript_quality` — caption quality for the preferred transcript, plus `invalid_words` (tokens whose stored times fail the cue check).
- `skip_section` — save a skip range. `start` and `end` are seconds or HH:MM:SS. Transcription, chapters, speakers, sound events, visual search, and faces leave the range alone. The video file stays. `trim=true` also deletes saved captions, chapters, speakers, sound events, visual samples, speech scores, and face samples in the range. `dry_run` checks the same preconditions and does not write. Requires `mcp:write`.
- `remove_skip_section` — delete one range by `zone_id` from `list_skip_sections`. Saved results stay, including face samples already stored. A finished transcript is not reopened. Removing a skip does not backfill faces or sound events that were never stored. `dry_run` checks the same preconditions and does not write. Requires `mcp:write`.
- `create_context_window` / `update_context_window` — bounds are checked against video duration
- `enqueue_context_windows` — queue generation for the current transcript fingerprint and jump the background line; returns `job_id` and `priority`
- `enqueue_transcribe` — queue full-video or bounded-range speech transcription. Returns a durable job id; an identical request reuses that job. Requires `mcp:write` and does not download models
- `enqueue_audio_events` — queue sound-event detection for one archived video, even when a set already covers the file
- `enqueue_missing` — queue the captions, speakers, context windows, and sound events this archived video is still missing. Jobs that already match the file stay put. Visual index stays off
- `release_parked_ml_jobs` — move claimable sweep rows at priority 200 or higher (queued, retry wait, waiting on a model, waiting on assets) to priority 160. An empty kind or `all` releases every kind. Leaves processing, paused, succeeded, failed, and cancelled rows alone, and leaves archive catchup off
- `set_ml_job_priority` — reorder one claimable ML job (lower numbers run first)
- `cancel_ml_job` — cancel one job, including an in-flight run
- `clear_ml_queue` — cancel queued, waiting, and in-flight jobs; `background_only=true` limits to archive-wide priority 200+ work
- `retry_ml_job` — requeue one failed, waiting, cancelled, or superseded ML job
- `index_visual_range` — queue CLIP indexing for a video or range; `dense=true` uses one-second samples
- `enqueue_download`
- `follow_channel` / `unfollow_channel`
- `index_channel_descriptions` — metadata-only crawl (titles/descriptions, no media)
- `create_creator` / `link_channel_to_creator` / `unlink_channel`
- `accept_creator_suggestion` / `dismiss_creator_suggestion`
- `add_tag` / `refresh_video_metadata`
- `join_show_note_room` / `wait_show_note_events` / `leave_show_note_room` — renewable agent presence and cursor-based room events
- `post_show_note_message` — add a message to the shared chronological room
- `add_show_note_comment` — create a Yjs-anchored comment from an exact revision and 1-based range
- `propose_show_note_patch` — submit a validated single-document unified diff for owner/host review; agents cannot approve it
- `watch_commenter` / `unwatch_commenter` — per-user watchlist (observe only)
- `dismiss_osint_flag` — close an open flag (does not enforce)
- `assert_commenter_link` — operator `kind=user` assertion between two ordered commenter ids
- `enqueue_comment_classify` / `enqueue_speech_tone` — queue ML jobs for a video
- `index_x_replies` — index public replies on an archived X status URL; empty extractor output fails visibly (no DMs/firehose)

## Show-note resources

`rewind://show-note/{id}` returns the note title, authoritative Markdown,
revision, parsed references, open and closed reviews, and room cursor. Use
`wait_show_note_events` as the compatibility path for clients without MCP
resource subscriptions. Access is evaluated as the token's owning user against
the note owner/host roster; possessing a note UUID never grants access.

## Prompts

- `find_quote` — search transcripts and cite
- `analyze_channel` — trajectory + relationships for one uploader
- `propose_rundown` — search transcripts/visuals, inspect frames, propose a show-note patch, and wait for human review
