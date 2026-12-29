# Storyboards and Stitch

Open **Creative → Storyboard** in a production. Create a board, add shots, then drag cards or use the arrows to set the running order. Click a card to edit its cast, staging, frames, script, camera movement, typography, effects, music and generation direction. Choose **Prepare generation** on the card to pass the shot to Cast & visuals. Use **Insert existing** to reuse a shot or sequence. Removing a card from a board leaves the shared item intact.

## Review and branch

- **Board settings** controls canvas, frame rate, soundtrack, music in-point, audio map, caption appearance and timed lines. Link an audio map made in Music & mix for beats, events and waveform. Select snap types and choose **Snap playhead** near a cut. **Set shot end** trims the active shot and moves later shots.
- Use Grid, Strip, Timeline or Presentation to inspect the plan. Play the board in the browser, scrub the keyframe pair and compare the incoming frame with the previous shot's exit. Sound and timing notes appear beside the player. The browser uses a dissolve to approximate movement between stills. Stitch uses hold frames and the selected segment transitions.
- **Branch** creates draft copies of the board and direct shots. Enable Freeze to expand linked sequences into individual draft shots. A linked sequence follows edits until frozen. Linked shots retain their own cues and direction. The parent board supplies the global script, soundtrack and canvas. **Compare** shows the changed fields by position.
- To mix under speech, set the desired attenuation in dB. The generated curve follows voice clips, dialogue, narration and timed speech markers. Protect music in a shot to leave it at full level. Save manual volume points to override automatic ducking. Stitch accepts 64 points per clip.
- **Build animatic** creates an editable draft cut. **Create Stitch cut** requires approval or locking of every participating board and shot. An attached end card also needs approval. Archive media first for video and audio tracks. Uploaded and library still images are copied into immutable project assets. Archive footage keeps its native audio. Generated takes and shots with `separate_audio:true` get editable audio clips. Stitch preserves the cut length, timed captions, cue tracks, section markers and typography holds. Caption burn-in remains an export choice.
- **Replace footage** previews source changes. Confirm to apply a single revision in Stitch. Unlock any locked guide frames first. **Stitch template** can copy an existing canonical arrangement and substitute footage. Saved templates check the original revision. Branch before changing the source when you need a frozen version. Existing workspace, source, discard and duplicate-cut checks still apply.

## MCP

`creative_inspect` returns current production data and revisions. Create the board and shots together using `creative_apply`. IDs are stable across reorder operations. Durations, source in-points, lyric timing and marker times are in microseconds.

```json
{
  "project_id": "PROJECT_UUID",
  "change": {
    "expected_revision": 4,
    "operation_key": "sequence-v1",
    "put": [
      {"id":"wide","kind":"shot","name":"Wide","data":{"duration_us":3000000,"scene":"Office","movement":"Slow push-in","lighting":"Window light"}},
      {"id":"detail","kind":"shot","name":"Insert","data":{"duration_us":2000000,"scene":"Office","transition_in":"fade","transition_us":250000}},
      {"id":"opening","kind":"storyboard","name":"Opening","refs":["wide","detail"],"data":{"shot_ids":["wide","detail"],"fps":30,"width":1920,"height":1080}}
    ]
  }
}
```

Pass `project_id`, `action` and `params` to `creative_run`. This read resolves the overlap into a 4.75-second cut.

```json
{"project_id":"PROJECT_UUID","action":"story_plan","params":{"board_id":"opening","near_us":2700000,"modes":["beat","scene","word"]}}
```

| Action | Parameters and result |
|---|---|
| `story_plan` | `board_id` returns numbered shots, project start and end times, overlaps, lines, ducking and continuity notes. Supply `compare_id` for field differences, or `near_us`, `radius_us` and `modes` for up to 30 nearby edit points. |
| `story_patch` | Supply `board_id`, `expected_revision` and `updates` such as `[{"id":"detail","data":{"lens":"50 mm","duration_us":2500000}}]`. Reorder via board `shot_ids`. A null field clears it. The default is preview. Add `commit:true` and `operation_key` to save. |
| `story_branch` | Pass `board_id`, `expected_revision`, `operation_key`, `name` and optional `freeze:true`. Returns the new board ID and revision. |
| `story_stitch` | Give `board_id`, `expected_revision` and optional `animatic:true`. Returns `stitch_id`, `stitch_revision` and `web_path`. Retrying the same board at the same revision reopens the existing cut. |
| `story_replace` | Preview with `stitch_id`, `stitch_revision`, resolved `segment_id`, `video_id` and optional `source_in_us`. Add `commit:true` and `operation_key` after checking the affected IDs. Audio stays on its existing lane. Use `separate_audio:true` to split attached audio. The equivalent Stitch operation is `conform_shot` with optional `kind:"separate_audio"`. |
| `story_template` | Pass `stitch_id` and optional `stitch_revision`, `title`, `replacements` keyed by segment or track clip ID and `titles` keyed by title or overlay ID. Check the preview document before setting `commit:true`. |

A shot can link `start_frame_id`, `end_frame_id`, `location_id`, `style_id`, `prop_ids`, `reference_ids`, `lyric_ids`, `music_id`, `voice_id`, `sound_id`, `end_card_id` and `video_id`. Each member of `cast` uses `character_id` plus optional `skin_id`, `expression_id`, `pose`, `position`, `blocking`, `performance`, `clothing`, `makeup` and `accessories`. A board accepts `music_id`, `music_in_us`, `map_id`, `lyric_ids`, `caption_style`, `duck_db` and a custom `envelope` of time_us/value pairs. Text poses in `text_keyframes` are shot-relative at_us/x/y values in canvas pixels. Each pose becomes an independently editable hold.
