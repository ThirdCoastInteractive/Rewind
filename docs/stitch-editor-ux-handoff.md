# Stitch editor UX: implementation handoff

## Goal and evidence

Make Stitch understandable as a visual editor: users should find media, identify and navigate edits, and understand what text, filters, and effects will look like before export. Preserve existing editing operations and document semantics.

This brief combines the user's feedback with a read-only browser inspection of a populated five-segment, approximately 60-minute project. The supplied project was empty. Editable controls, live changes, and export parity were not exercised in the browser; verify them in an editable fixture before treating proposed solutions as confirmed defects. The reference project displayed its content while also reporting `stitch project not found` in view-only mode.

## 1. Timeline and navigation

The overview compressed short clips to nearly invisible marks and used generic `Clip` labels. Fit selection worked: selecting a 4.8-second opening clip expanded it to nearly the viewport width. At that zoom only `0.0s` remained visible on the ruler, whose template supplies 11 fixed ticks for the whole project. The timeline already has thumbnails and waveform elements; inspect loading, availability, sizing, and zoom behavior before replacing them.

- Give clips meaningful source names, recognizable imagery and, where available, useful audio waveforms. Show a clear fallback when media is unavailable or still loading. Make short items and boundaries discoverable at overview scale without misrepresenting their actual time or making hit areas alter trim behavior.
- Generate ruler ticks from the visible time range and zoom level, with readable timecodes and frame-level detail at close zoom. Keep ruler, playhead, tracks, and scroll synchronized.
- Retain minus, plus, slider, Fit sequence, and Fit selection. Indicate the visible time span or equivalent meaningful scale. Zoom around a predictable anchor (pointer when appropriate, otherwise playhead or viewport center), preserving it within viewport boundaries.
- Extend Fit selection to selected captions and overlays as well as clips, including multiple selected items. Clearly disable or explain it with no eligible selection. Fit sequence must show both ends of the sequence.
- Keep clip selection, trim, split, reorder, snapping, keyboard navigation, and undo working; show selection consistently across timeline, inspector, and preview. Avoid creating a huge number of DOM nodes or media requests for long projects.

Starting points: `cmd/web/templates/stitch_editor_timeline.templ`, `static/js/stitch-workspace.js`, and the timeline styles and existing workspace tests. Check existing thumbnail and waveform data paths and cache behavior.

## 2. Sources

Opening Sources in the inspected session initially displayed “Open Sources to load matching videos and clips,” even though the panel was open. Refresh produced a long list of titles and raw-second durations. In editable mode the template includes an Add to sequence action, which was not tested.

- Load or clearly initiate loading when entering Sources. Present search and useful source distinctions prominently, with thumbnails, readable duration, source identity, and a clear add action. Show useful loading, no-results, error, and unavailable-media states.
- Keep the default flow compact; progressively disclose advanced source details. Make it clear what gets added and where. Preserve access to clips and archived videos, pagination/search behavior, permissions, and source time ranges.
- Confirm results and selected state remain coherent after changes and SSE patches; do not make the user repeatedly refresh a panel to see current results.

Starting points: `cmd/web/templates/stitch_workspace.templ` and `cmd/web/templates/stitch_editor_sources.templ`.

## 3. Layers and text

The inspected Layers panel showed a list followed by details for one layer. Editable source exposes many fields at once. A read-only text layer displayed X 7000%, Y 88000%, W 178000%, and H 13000%. The template multiplies stored values by 100, while the current control-traceability wiki describes overlay geometry in canvas pixels. Investigate model, existing documents, form parsing, preview, and renderer together before changing units or saving any values.

- Make the default list a compact visual inventory: type, descriptive text or thumbnail, timing, visibility, and stacking order; provide an obvious add action. Select an item to reveal grouped controls. Keep advanced numeric controls available, with truthful units.
- Link selection across list, timeline, and canvas. Where supported, move and resize directly on the canvas with visible bounds; retain accessible keyboard and numeric alternatives. Make timing and stacking understandable and preserve existing layer types and ordering.
- Offer legible text style previews using the actual text and font, plus immediate feedback on content, color, size, position, outline, and relevant styling. Indicate when a layer lies outside the playhead or canvas rather than appearing to have vanished.
- Verify conversion and round trips for pixel geometry, zero values, legacy documents, and non-default canvas sizes. Never silently overwrite existing geometry during a cosmetic change.

Starting points: `cmd/web/templates/stitch_editor_layers.templ`, overlay form handling in `cmd/web/handlers/api/stitch_api/editor.go`, and `internal/stitch/model.go`.

## 4. Filter, effect, caption, and text previews

The editor offers a live preview and explicit processed frame and three-second preview controls. The control-traceability wiki says the player approximates the picture look and sliders; an extra FFmpeg chain appears in export. It also documents a separate caption-style preview and notes that browser preview parity is not fully verified. The caption preview template has a debounced server preview and currently gates its controls on canvas shape. Do not assume that every effect is already previewed accurately, or that a rendered sample proves the live player matches export.

- Make looks, filters, transitions/effects, caption styles, and text choices visually discoverable: show representative preview tiles or swatches where appropriate, with names, selected state, and a clear reset. Use the user's current frame/content when practical; provide a fallback and loading state. Show animation or transition effects in motion rather than implying that a still image demonstrates motion.
- Changes should produce immediate, clearly scoped feedback in the main preview. Distinguish a fast approximation from a processed render and explicitly identify effects that cannot be represented live. Avoid presenting a stale image as the result of the current settings.
- Provide an accessible way to compare before/after and request an export-faithful frame or bounded motion sample at the current playhead. Show loading, failure, and revision/staleness state; avoid uncontrolled render jobs on every slider movement. Keep playback responsive while a processed preview is pending.
- Preview actual text, caption wrapping, fonts, placement, animation, and safe-area effects on the project canvas. Clarify whether a preview affects the selected item or the whole project, and whether the effect applies to preview only or export. Investigate landscape and portrait behavior and font availability.
- Test preview against rendered export for representative looks, extra filters, transitions, text and caption styles, with differences documented where exact parity is not feasible. Include rapid input, seeking, undo, changes while rendering, and failed or unavailable media.

Starting points: `cmd/web/templates/stitch_caption_preview.templ`, `cmd/web/templates/stitch_editor_layers.templ`, project settings and preview templates, `static/js/stitch-workspace.js`, and the current `docs/engineering/stitch-control-traceability` wiki page. Follow the renderer and actual controls before deciding which preview path to extend.

## 5. Access state and validation

Investigate why a view-only project can display its preview and sequence while the editor reports `stitch project not found`. Show an accurate permission, loading, or missing-project state and do not imply data is missing when it is visible.

Use an editable fixture with a long and a short clip, multiple sources, captions, text and image layers, a transition, and a picture look; include missing media and portrait/landscape canvases. Exercise opening, search, selection, zoom at beginning/middle/end, timeline edits, undo/redo, preview and export. Verify keyboard access, labels, focus, narrow layouts, and responsive performance with a long project. Check actual persisted revisions and at least one rendered result. Existing mocked browser tests are useful but do not establish production browser-to-render parity.

Suggested sequence: (1) fix the layer units and misleading access state after reproducing them; (2) adaptive ruler and zoom navigation; (3) visual timeline and simplified Sources/Layers; (4) effect/text discovery and preview fidelity. The order can change after editable workflow validation.

## 6. MCP interface and agent workflows

The editor already has substantial MCP coverage. `stitch_inspect` returns the document, resolved items and revision; `stitch_apply` supports batched, revision-checked operations including overlays, captions, segment edits and settings, with dry-run; history, undo, redo and wait exist. `stitch_frame` renders a PNG, `stitch_preview` renders up to four seconds of motion, and `preview_caption_frame` renders a caption frame. Fonts can be listed. Avoid duplicating these operations just to mirror UI buttons.

The following are implementation and contract improvements to investigate alongside the UI work:

- **Discoverable, typed editing contract.** The exposed `stitch_apply` operation contains nested `overlay`, `settings`, and related values that appear as `unknown` in the client-facing tool declaration; the tool description does not explain the full operation catalog, units, enum values, or examples. Verify the generated MCP schema as received by real clients, then expose usable nested schemas and a discoverable catalog with examples for adding and editing text, geometry, looks and effects. Include canvas pixels versus normalized values, microseconds versus seconds, defaults, and valid ranges. Keep the operation catalog and schema derived from the same authoritative model where feasible.
- **Safe partial changes.** `set_settings` replaces the settings object and `upsert_overlay` inserts or replaces an overlay. Document the read–merge–dry-run–commit pattern and revision conflicts; evaluate presence-aware patch operations for changing a look, one effect, or one layer property without unintentionally resetting unrelated values. Preserve intentional false, zero, and empty values. Do not silently change existing operation semantics.
- **Preview before committing.** The current dry-run reports the proposed document/diff, while the documented frame and motion tools render a project revision. Verify whether a hypothetical dry-run result can be rendered; the exposed tool contracts do not provide an obvious way to preview an uncommitted look or text change. If absent, add a bounded, non-persisting candidate preview that accepts validated operations against an explicit revision, returns an image or short motion result with provenance, does not create a durable edit/export, and handles conflicts. Reuse the canonical rendering path and existing limits.
- **Discover visual choices and media.** Assess whether existing archive search and asset tools give agents the same source identity, timing, thumbnails, waveform availability and status that the revised UI needs. `get_video_assets` reports derived video asset status; that alone is not evidence of a Stitch-specific visual source browser or image-overlay upload path. Verify those workflows before adding tools. Provide discoverable supported look/effect/font choices and limitations rather than requiring agents to guess valid JSON or FFmpeg strings.
- **Inspect and verify outcomes.** Ensure returned state makes resolved clip, caption, layer, source, timing and geometry relationships understandable, with explicit units and revision. Document preview fidelity, render status/errors and the revision rendered. Frame previews cannot establish animation or audio behavior; use motion and rendered-output checks where relevant. Avoid exposing timeline zoom and panel selection as durable project edits: those are client presentation state unless a separate collaboration need is established.
- **Permissions and side effects.** Document ownership and editor access consistently. The current `stitch_inspect` implementation calls `Store.Enable`, so check and document its legacy-project initialization side effect rather than assuming inspection is always strictly read-only. Frame/preview contracts also note legacy import on first render. Keep candidate previews bounded, access-checked, and explicit about writes and asset lifetimes.

MCP acceptance: from a fresh client, discover valid inputs without reading Go, inspect an editable project, dry-run and apply a text or look change while preserving unrelated settings, handle a stale revision, inspect and undo the result, and compare a frame and short motion preview with the corresponding export. Cover zero/false/empty values, existing pixel coordinates, permissions, invalid choices, missing media, and any added no-write preview guarantee. Test the actual advertised tool schema and MCP responses as well as underlying operations.
