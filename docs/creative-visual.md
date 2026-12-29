# Cast and visuals

Open **Creative → Cast & visuals** inside a production. A character can represent an existing person or be fictional. The character's identity and mannerisms persist across skins. Attach clothing, makeup and accessories to a skin, and save expressions separately. In Storyboard, select a character, skin and expression together. Per-shot clothing, makeup and accessory choices take precedence over the skin.

## Collect and reuse a reference

1. Open **People → a profile → Characters → Manage appearances** to start with the person already linked. Alternatively, use **Find in People** while editing a character. Search the gallery by alias, costume, name or tag.
2. On an archive video, right-click the picture and select **Save frame as a reference**. Shift-right-click retains the browser menu. Select the production and check the source time in **Capture**. Use **Find indexed faces** to inspect up to 12 detections from the next minute. Pick a candidate or draw a crop, then preview and save. The reference retains requested and actual frame times, the source and the crop.
3. For existing images, upload or select a library image in **Library**, then choose **+ Reference** in Gallery. Reuse the same reference ID for shot keyframes, expressions, props, styles and research. To make an image available in the thumbnail editor, use **Save to thumbnail library**. This exports a deduplicated PNG plate and stores its version ID on the reference.
4. Approve references individually. A style can have accepted and rejected examples. Mark one approved style as the project default. A shot-specific style takes precedence.
5. In **Cast sheet**, select a shot to collect relevant approved references. You can also pick up to 16 images manually, including candidates under review. Use full-body views for lineups, drag to reorder, then set relative height and build from 0.5 to 1.5. Preview before saving. The resulting item retains image IDs and proportions.

## Prepare and review a generation

Select a shot in **Generation**, choose a provider and preview the prompt. Enter a show to include matching approved preferences and lore. Project-wide preferences and approved lore linked to the shot or a cast member are also included. Review the compiled text before exporting. Notes above 2,048 bytes are omitted. Local SDXL-Lightning runs through Rewind's existing ML queue and supports only text-based backgrounds and clipart. Its normal model installation, size limits and fixed exclusions apply. It receives no reference photographs or cast descriptions from the compiler.

For an external image or video provider, the handoff is manual. Set the model, exact dimensions, seed and estimated cost. The request includes approved references, the opening image and, for video, the closing image and shot duration. Review or edit the prompt before saving. Set starting credits, a spending limit and concurrency in the queue. These are operator-entered project values, without automatic billing synchronization.

Approve jobs, then dispatch each one explicitly. Pausing blocks new dispatches. An external handoff reserves credits and enters **uncertain**. Choose **Download with references** for a ZIP containing request.json and up to 16 approved JPEGs (12 MiB total). The manifest identifies the first and last frames. Agents can request the same ZIP with `visual_package` and the current `expected_revision`. Submit to the selected provider and record its job ID. Reconcile unknown outcomes with the provider before recording a failure reason. A completed handoff requires the provider job ID and a matching media type. Completing a handoff records its receipt and creates a draft take in one revision. Retrying creates a new draft with a new seed. **Update status** reads an existing local job. Completed, submitted and uncertain jobs count toward the budget. Generic edits and restores that would rewrite a dispatched job are refused. Restore selected assets instead. No project change can reverse a provider charge.

Attach outputs from **Library** or an archive video UUID under **Takes**. Play takes together, rate and approve your choice. **Inspect video** samples up to 30 seconds at four frames per second and shows a contact sheet. It flags possible freezes, blank frames, abrupt changes, unusually high edge noise, framing mismatches and differences from a reference. Optional OCR checks sample frames when Tesseract is on the server path. Camera movement and lighting changes can trigger review cues. Check identity, morphing and direction by eye.

**Separate sound** creates an editable session in **Music & mix** referring to the original audio. A regular pulse is a cue to listen for unwanted music. **Promote to shot** replaces the shot picture, preserves its timing and returns the shot to draft. Existing Stitch edits remain intact. For an uploaded video, add the file to the shared archive through **Library** and check the ingest job before converting or replacing footage in Stitch.

## Agent workflow

Use `creative_inspect` to see available actions and the current production revision. Call `creative_run` with the project ID, action and params. Replace the example IDs below with actual IDs. Search `search_transcripts` or `search_visual_moments` for candidate timestamps and `visual_people` for a person ID.

```json
{
  "project_id": "<production UUID>",
  "action": "visual_capture",
  "params": {
    "source_id": "<archive UUID>",
    "at_us": 5280000,
    "crop": [0.25, 0.1, 0.45, 0.8],
    "name": "Laugh in profile",
    "view": "expression",
    "character_id": "lead",
    "expression_id": "laugh",
    "tags": ["profile", "laugh"]
  }
}
```

`visual_frame` previews the same crop. `visual_capture` and `visual_lineup` return items for `creative_apply`. Put the returned whole item in `change.put` with a fresh operation key and the expected revision. For generated audio, put the `mix` returned by `visual_sound`. Other examples follow.

| Action | Params |
| --- | --- |
| visual_people | `{"q":"Taylor"}` |
| visual_candidates | `{"video_id":"<archive UUID>","start_us":10000000,"duration_us":30000000}` |
| visual_find | `{"kind":"skin","q":"raincoat","character_id":"lead"}` |
| visual_sheet | `{"shot_id":"arrival"}` |
| visual_lineup | `{"reference_ids":["left","right"],"heights":{"left":1.1},"builds":{"right":0.9}}` |
| visual_library | `{"id":"left"}` |
| visual_compile | `{"shot_id":"arrival","provider":"video","seed":32,"width":1920,"height":1080}` |
| visual_dispatch | `{"id":"request-1","expected_revision":12}` |
| visual_poll | `{"id":"local-job","expected_revision":13}` |
| visual_reconcile | `{"id":"request-1","expected_revision":14,"job_id":"external-11","state":"complete","media_id":"output-1"}` |
| visual_inspect | `{"source_id":"take-media","reference_id":"left","shot_id":"arrival","aspect":1.77778,"ocr":true}` |
| visual_sound | `{"take_id":"take-1"}` |

Use the object returned by `visual_compile` as a new `generation` item's `data`. Add integer `cost` and optional `dependencies` containing existing item IDs. Use the union of `source_ids`, `reference_ids` and `dependencies` for `refs`. Store the budget in one `generation_budget` item with `data` such as `{"limit":40,"credits":60,"max_active":2,"paused":false}`. Dispatch requires approval and saves a revision directly. Refresh the project after dispatch, including after a transport interruption. An external request remains reserved until reconciled. Use `visual_reconcile` to record its state and provider job ID. For a confirmed failure pass `state: "failed"` with a `reason`. The dispatch, poll and reconciliation actions save their own revisions.

Store a `take` with `shot_id`, optional `generation_id`, one of `media_id` or `video_id`, and optional `rating` from 0 to 5. To promote an approved take, update the shot's `take_id`, set `video_id` or `start_frame_id`, clear the previous video when choosing a still, and return the shot to draft. Use `story_replace` to preview the change in an existing Stitch cut before applying.
