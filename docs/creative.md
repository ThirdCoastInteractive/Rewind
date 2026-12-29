# Creative productions

Open **Studio → Creative** at `/creative`. Name a production, add media and switch between the editors with the tabs above the workspace. Use the arrow keys on the tabs to move between tools. Bookmark the URL to return to the same production and tab.

## A first cut

1. Open **Library**. Upload an image or recording, link an existing archive video by UUID, or search the image library and audio beds. Copying from another production brings over the selected item and its linked items. The copy can diverge from the original.
2. Build a [cast and reference set](creative-visual.md) or start in **Writing & lore** with a rough scene. Select text in a saved draft to comment on just that passage. **Save as alternate** keeps the first draft.
3. Lay out [shots and an animatic](creative-story.md). Add a title and choose **Glitch** to preview a short series of horizontal jumps. Use [Music & mix](creative-audio.md) to mark beats, compare recordings and prepare an audio mix.
4. For source audio and video that only exist as uploads, use **Add to shared archive for Stitch**. This queues an archive import and makes the material available under the archive's access rules. Audio imports have a black picture. Check the job in Library to link the resulting video.
5. Review the cut. Approve the board, its shots and any end cards in **Overview**, then choose **Create Stitch cut**. **Build animatic** allows work in progress. Return to Overview for the linked timelines and their latest export jobs.

## Notes, approvals and revisions

A production belongs to one account in one workspace. The web editor and agents authorized for that account work on the same revisions. Assigning an item records responsibility. It does not grant another account access.

- Use **Overview → Add work** for tasks, comments, decisions or export notes. Link a task to its dependencies. It becomes ready when each dependency is approved or locked.
- In Library, choose **Review & comment**. Drag a rectangle over an image, or mark the in and out points on a recording. Reopen the item to jump to a note and resolve it. Video marks use the displayed frame timestamp when available. Other players fall back to the playhead position. Times are recorded in microseconds.
- Approval applies to individual items. To edit a locked item, first change its status to approved and save that revision. **Inspect & revise** exposes the item name, linked IDs and JSON properties for advanced changes.
- When a newer revision appears, finish copying any unsaved work before refreshing. A stale save fails. **History** compares revisions by item. Restoring creates another revision and retains prior versions. It does not reverse external jobs, credit use or independent edits in Stitch.

## Branding

Open **Studio → Branding** at `/branding` to search across the Creative productions you can access. Brand or channel and source show are independent filters. Use **Filters** for running time, aspect ratio, vocals and favorites. Select a result to see its production revision, approval and media. The play button switches the current audition. **Edit in Creative** opens the source item. Existing `/creative?project=…&tab=branding` bookmarks still open the design tools.

In Creative, link a finished video on an end card, set its duration, and check **Sound included in video** if it already contains the soundtrack. Keep the source cue linked for separate audition or download. A silent video can use an approved paired cue. Placement guides only appear in the preview. Save an alternate under its own item ID to keep both options available.

In Stitch, open **Choose end card** in Edit or Sources. A marked final card defaults to **Replace end card**. Otherwise the picker defaults to **Append**. You can explicitly choose the named final segment for replacement. **Preview transition** plays the last three seconds of content into the proposed card. Check both durations and resolve any conflicting tracks, captions, effects or links first. A single undo restores the old cut.

Drafts and designs are available to audition in their owner's library. Placement requires an approved or locked card, a matching approved or locked rendered video in the archive, and the same approval for any independently played cue. The embedded soundtrack plays once. To use an upload, add it to the shared archive, check progress and link the completed video. Retrying a failed ingest reuses the same job. A change to the source production requires refreshing the selection. Existing timelines keep their original archive IDs.

For agents, `branding_search` takes optional `query`, `role`, `brand`, `show`, `status`, `aspect`, `vocals`, `favorite`, `min_us` and `max_us`. Pass the returned `asset_id` and `version` to `branding_inspect` or `branding_preview`. For a dry run, call `branding_apply` with the following fields.

```json
{
  "project_id": "<target Stitch UUID>",
  "expected_revision": 7,
  "asset_id": "<source production UUID>/<item ID>",
  "version": 4,
  "mode": "replace",
  "operation_key": "replace-end-card-1",
  "dry_run": true
}
```

Use `target_segment` to explicitly select an unmarked final segment. Omit it for `append`. Review the proposed changes, warnings and microsecond end times, then set `dry_run` to false. Retry a lost response with the same key and payload. Use `stitch_undo` to undo the saved revision.

**End cards** defaults to Glitch for new titles. Use **Preview** to check the movement or choose **Fade in** or **Still**. Adjust the normalized position and size of the title, recommended video and subscribe areas. The placement check rejects overlaps and out-of-bounds boxes. Stitch receives the title, artwork and cue. The guide boxes reserve space for interactive platform elements that you configure when publishing.

Use **Extract a sound** on a recording in the production. Set a scan window and cut length, then audition the suggested passages. Save variants with a shared family and a target duration. Each cut retains its source ID and time range. The attack and decay estimates are listening aids.

**Show packages** groups artwork, cues, end cards and editorial preferences. Approve a package and the cues it should use. In **Soundboard**, filter approved candidates by show, mood, vocals and duration. Favorites get twice their original weight. Excluded cues and cues still on cooldown are skipped. **Preview rotation** checks the shot length and proposes a cue. Confirming attaches it, records use and returns the shot to draft. Rotation runs when you attach a cue, so repeated exports of that shot retain the same audio.

## Archive research

Use **Search archive** to look up a phrase or search for a selection in a draft. For new ideas, enter a creator UUID and choose **Discover recurring phrases**. Each page compares up to 12 episodes and 24,000 words per episode. Audio ranking checks up to eight performances. Examine the timestamps, speaker matches and linked sources before saving lore. These rankings cannot establish a speaker's intent or verify that a joke is appropriate.

Use **Reference board** to pin media, drafts and other production items. Drag pins by their titles and save the layout. Mark show preferences and lore approved when they should inform agent work.

## MCP

Use `creative_inspect` without arguments to list productions and get the current action catalog with parameter descriptions and write requirements. Pass `project_id` to read a production. Add `history: true` for revision history, `revision` for a previous version, or `item_id` for one item.

For example, call `creative_apply` with the following arguments to start a production.

```json
{
  "change": {
    "name": "Studio opener",
    "expected_revision": 0,
    "operation_key": "opener-create-1",
    "put": [
      {"id":"draft","kind":"writing","name":"Opening","data":{"text":"A quiet room."}},
      {"id":"review","kind":"task","name":"Review the opening","refs":["draft"],"data":{"priority":3}}
    ]
  }
}
```

Use the returned ID as `project_id` for subsequent calls. Supply the current `expected_revision`, a new `operation_key` and a brief `summary`. Use `put` for complete items, `delete` for IDs or `restore` for an earlier revision. Use `dry_run: true` to validate first. Retry a lost response with the same key and payload. A changed request needs its own key.

Call `creative_run` with a project ID, an action and its parameters. This example previews an edit to the first draft.

```json
{
  "project_id": "<returned project UUID>",
  "action": "revise_text",
  "params": {
    "id": "draft",
    "expected_revision": 1,
    "operation_key": "opening-word-1",
    "start": 2,
    "end": 7,
    "original": "quiet",
    "replacement": "dark",
    "dry_run": true
  }
}
```

Text offsets count Unicode code points, with the end excluded. Media times use microseconds. Use `dashboard` to check ready work, latest activity and missing media, `claim` for ownership and `context` for approved briefs, preferences and lore. Use `preview` with `source` and `duration_us` for up to 30 seconds of audio or set `video: true` for up to 12 seconds of video. Some actions return candidate items to save with `creative_apply`. Read the action description before submitting changes.

## Storage and dependencies

The web page uses Rewind's templ layout and controls, Datastar interactions and JavaScript for editing and playback. Web and MCP use the same Go service and sqlc queries. Migration 00292 stores versioned documents and links to Stitch. Each revision supports up to 5,000 items and 8 MiB of JSON. Browser uploads allow 256 MiB per file. The MCP upload action accepts up to 8 MiB of decoded media.

Creative stores uploaded media under `EXPORTS_DIR/.creative/<tenant>/<owner>`. The default Compose location is `./bin/exports/.creative`. Keep this hidden folder and its permissions intact. Linked archive recordings stay in their original locations.

Media processing needs FFmpeg and FFprobe. See the editor guides for optional local models, alignment and stem separation. External generation uses a request handoff and recorded job receipts. The workspace estimates credits from supplied costs. Check the provider's actual usage before retrying a job.
