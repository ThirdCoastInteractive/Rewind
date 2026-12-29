package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/events"
	"thirdcoast.systems/rewind/internal/jsnum"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

type stitchInspectArgs struct {
	ProjectID string `json:"project_id"`
	StartUS   *int64 `json:"start_us,omitempty"`
	EndUS     *int64 `json:"end_us,omitempty"`
}
type stitchApplyArgs struct {
	ProjectID        string             `json:"project_id"`
	ExpectedRevision *int64             `json:"expected_revision"`
	OperationKey     string             `json:"operation_key"`
	Summary          string             `json:"summary"`
	Operations       []stitch.Operation `json:"operations"`
	SnapSilence      bool               `json:"snap_silence,omitempty"`
	SnapMaxShift     jsnum.F            `json:"snap_max_shift,omitempty"`
	DryRun           bool               `json:"dry_run,omitempty"`
	settingsRaw      []json.RawMessage  `json:"-"`
}

// UnmarshalJSON preserves explicit position coordinates in new MCP operations.
// Stored Stitch documents are decoded through the model directly, so their
// legacy zero coordinates retain the historical fallback unless position_set
// was persisted.
func (a *stitchApplyArgs) UnmarshalJSON(data []byte) error {
	type plain stitchApplyArgs
	var decoded plain
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*a = stitchApplyArgs(decoded)
	raw, err := operationSettingsRaw(data)
	if err != nil {
		return err
	}
	a.settingsRaw = raw
	return stitch.MarkExplicitCaptionPositions(data, a.Operations)
}

type stitchHistoryArgs struct {
	ProjectID     string `json:"project_id"`
	AfterRevision int64  `json:"after_revision"`
	Limit         int    `json:"limit"`
}
type stitchWaitArgs struct {
	ProjectID     string `json:"project_id"`
	AfterRevision int64  `json:"after_revision"`
	TimeoutMS     int    `json:"timeout_ms"`
}
type stitchMoveArgs struct {
	ProjectID        string `json:"project_id"`
	ExpectedRevision *int64 `json:"expected_revision"`
	OperationKey     string `json:"operation_key"`
	Summary          string `json:"summary"`
}

func validateEditorRequest(key, summary string, rev *int64, n int) error {
	if rev == nil {
		return fmt.Errorf("expected_revision is required")
	}
	if len(strings.TrimSpace(key)) < 1 || len(key) > 200 {
		return fmt.Errorf("operation_key must be 1-200 characters")
	}
	if n < 1 || n > stitch.MaxExpandedOps {
		return fmt.Errorf("operations must contain 1-%d items", stitch.MaxExpandedOps)
	}
	return nil
}

// stitchApplyInputSchema is the client contract for stitch_apply.
// json.RawMessage fields are JSON values, not byte arrays, and segment look,
// speed, and transition lengths stay on the generated object schemas.
func stitchApplyInputSchema() *jsonschema.Schema {
	schema, err := jsonschema.For[stitchApplyArgs](nil)
	if err != nil {
		panic(err)
	}
	if ops := schema.Properties["operations"]; ops != nil {
		patchOperationItemSchema(ops.Items)
	}
	return schema
}

func registerStitchEditorTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	registerAlternateCut(srv, dbc)
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "stitch_effect_catalog", Description: "List timed picture effects, cut transitions, and reaction inset recipes for stitch_apply. Works without opening a project."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, _ *struct{}) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(map[string]any{
			"presets": ffmpeg.StitchEffectPresets(), "transitions": stitch.TransitionKinds(),
			"timing":  "Choose start_us and either length_frames or end_us (exclusive). Effects occupy separate ranges of at most 8 seconds, or 2 seconds for reverse. Sound and captions follow project time.",
			"editing": "Send recipes as operations to stitch_apply. Use dry_run or stitch_candidate_preview before committing. stitch_inspect returns effects and IDs for a time range. Reuse target_id to replace an effect, or use delete_effect.",
			"recipes": []stitch.Operation{
				{Type: "upsert_effect", TargetID: "beat-punch", Kind: "punch_in", StartUS: 2000000, LengthFrames: 6, Parameter: "beat"},
				{Type: "upsert_effect", Kind: "freeze", StartUS: 3000000, EndUS: 3500000},
				{Type: "set_cut_transition", TargetID: "INCOMING_SEGMENT_ID", Transition: &stitch.Transition{Kind: "zoomin", DurationUS: 250000}},
				{Type: "add_reaction_inset", Clip: &stitch.TrackClip{VideoID: "VIDEO_ID", StartUS: 3000000, DurationUS: 1500000}},
			},
		})
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "stitch_inspect", Description: stitchInspectDescription}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *stitchInspectArgs) (*mcpsdk.CallToolResult, any, error) {
		tok := tokenFrom(ctx)
		if tok == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		id, e := parseUUID(a.ProjectID)
		if e != nil {
			return nil, nil, e
		}
		store := stitch.NewStore(dbc)
		x, e := store.Enable(ctx, tok.UserID, id)
		if e != nil {
			return nil, nil, e
		}
		if (a.StartUS == nil) != (a.EndUS == nil) {
			return nil, nil, fmt.Errorf("start_us and end_us must be provided together")
		}
		if a.StartUS != nil && (*a.StartUS < 0 || *a.EndUS <= *a.StartUS) {
			return nil, nil, fmt.Errorf("invalid inspect range")
		}
		if a.EndUS != nil {
			if *a.EndUS > stitch.DocumentEndUS(x.Document) {
				return nil, nil, fmt.Errorf("inspect range exceeds project duration")
			}
		}
		return jsonResult(stitchState(x, a.StartUS, a.EndUS))
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "stitch_apply", InputSchema: stitchApplyInputSchema(), Description: stitchApplyDescription()}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *stitchApplyArgs) (*mcpsdk.CallToolResult, any, error) {
		if e := requireWrite(ctx); e != nil {
			return nil, nil, e
		}
		a.Summary = boundEditorSummary(a.Summary)
		if e := validateEditorRequest(a.OperationKey, a.Summary, a.ExpectedRevision, len(a.Operations)); e != nil {
			return nil, nil, e
		}
		tok := tokenFrom(ctx)
		if tok == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		id, e := parseUUID(a.ProjectID)
		if e != nil {
			return nil, nil, e
		}
		store := stitch.NewStore(dbc)
		var opened stitch.Snapshot
		if a.DryRun {
			opened, e = store.ReadSnapshot(ctx, tok.UserID, id)
		} else {
			opened, e = store.Enable(ctx, tok.UserID, id)
		}
		if e != nil {
			return nil, nil, e
		}
		if a.DryRun && opened.Revision != *a.ExpectedRevision {
			return &mcpsdk.CallToolResult{IsError: true}, map[string]any{"error": "revision_conflict", "current_revision": opened.Revision}, nil
		}
		ac := ActorFrom(ctx)
		actor := stitch.Actor{Kind: string(ac.Kind), ID: ac.ID, Name: ac.ClientName}
		ops := stitch.CanonicalizeOperationAliases(a.Operations)
		var snaps []snapNote
		var r stitch.Result
		if a.SnapSilence {
			ops, snaps, e = snapStitchOperations(opened.Document, ops, float64(a.SnapMaxShift))
			if e != nil {
				return nil, nil, e
			}
		}
		ops, e = mergeSetSettings(opened.Document.Settings, ops, a.settingsRaw)
		if e != nil {
			return nil, nil, e
		}
		if a.SnapSilence {
			if a.DryRun {
				r, e = store.DryRun(ctx, tok.UserID, id, *a.ExpectedRevision, ops)
			} else {
				r, e = store.CommitApplied(ctx, tok.UserID, id, *a.ExpectedRevision, strings.TrimSpace(a.OperationKey), actor, a.Summary, a.Operations, ops, clampShift(float64(a.SnapMaxShift)))
			}
		} else {
			if a.DryRun {
				r, e = store.DryRun(ctx, tok.UserID, id, *a.ExpectedRevision, ops)
			} else {
				r, e = store.Commit(ctx, tok.UserID, id, *a.ExpectedRevision, strings.TrimSpace(a.OperationKey), actor, a.Summary, ops)
			}
		}
		if e != nil {
			var hit *stitch.SameWorkError
			if !a.DryRun && errors.As(e, &hit) && hit.State == "overlap_needs_override" {
				row, err := dbc.Queries(ctx).GetStitchReviewState(ctx, &db.GetStitchReviewStateParams{ID: id, UserID: tok.UserID})
				if err == nil && row.Revision == *a.ExpectedRevision {
					if proposal, err := stitch.StageAlternate(row, hit, a.Summary, ops); err == nil {
						return jsonResult(map[string]any{"state": hit.State, "allowed_action": "request_approval", "retryable": false,
							"message":    "Edit staged. Obtain explicit user approval for this overlap before calling stitch_confirm_overlap, or confirm in Stitch.",
							"project_id": hit.ProjectID.String(), "overlap_us": hit.OverlapUS, "start_us": hit.StartUS, "end_us": hit.EndUS,
							"youtube_video_id": hit.YouTubeID, "pending_project_id": id.String(), "proposal_digest": proposal.Digest})
					}
				}
			}
			if result, data, callErr, ok := stitchToolRefusal(e); ok {
				return result, data, callErr
			}
			if ce, ok := e.(*stitch.ConflictError); ok {
				return &mcpsdk.CallToolResult{IsError: true}, map[string]any{"error": "revision_conflict", "current_revision": ce.CurrentRevision}, nil
			}
			return nil, nil, e
		}
		out := stitchResult(r)
		if a.DryRun {
			out["dry_run"] = true
			out["revision"] = opened.Revision
			delete(out, "edit_id")
			delete(out, "summary")
			if r.Revision != opened.Revision {
				out["would_revision"] = r.Revision
			}
			out["diff"] = map[string]any{
				"changed_ids":     r.ChangedIDs,
				"captions_before": len(opened.Document.Captions),
				"captions_after":  len(r.Document.Captions),
				"segments_before": len(opened.Document.Segments),
				"segments_after":  len(r.Document.Segments),
				"overlays_before": len(opened.Document.Overlays),
				"overlays_after":  len(r.Document.Overlays),
			}
		}
		if a.SnapSilence {
			if r.Replayed {
				out["replayed"] = true
			} else {
				out["snaps"] = snaps
			}
		}
		return jsonResult(out)
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "stitch_history", Description: "Read owned stitch edit history."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *stitchHistoryArgs) (*mcpsdk.CallToolResult, any, error) {
		tok := tokenFrom(ctx)
		if tok == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		id, e := parseUUID(a.ProjectID)
		if e != nil {
			return nil, nil, e
		}
		r, e := stitch.NewStore(dbc).History(ctx, tok.UserID, id, a.AfterRevision, a.Limit)
		if e != nil {
			return nil, nil, e
		}
		return jsonResult(map[string]any{"events": r})
	})
	move := func(redo bool) func(context.Context, *mcpsdk.CallToolRequest, *stitchMoveArgs) (*mcpsdk.CallToolResult, any, error) {
		return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *stitchMoveArgs) (*mcpsdk.CallToolResult, any, error) {
			if e := requireWrite(ctx); e != nil {
				return nil, nil, e
			}
			tok := tokenFrom(ctx)
			if tok == nil {
				return nil, nil, fmt.Errorf("authentication required")
			}
			id, e := parseUUID(a.ProjectID)
			if e != nil {
				return nil, nil, e
			}
			ac := ActorFrom(ctx)
			act := stitch.Actor{Kind: string(ac.Kind), ID: ac.ID, Name: ac.ClientName}
			var r stitch.Result
			a.Summary = boundEditorSummary(a.Summary)
			if e := validateEditorRequest(a.OperationKey, a.Summary, a.ExpectedRevision, 1); e != nil {
				return nil, nil, e
			}
			if redo {
				r, e = stitch.NewStore(dbc).Redo(ctx, tok.UserID, id, *a.ExpectedRevision, a.OperationKey, act, a.Summary)
			} else {
				r, e = stitch.NewStore(dbc).Undo(ctx, tok.UserID, id, *a.ExpectedRevision, a.OperationKey, act, a.Summary)
			}
			if e != nil {
				if result, data, callErr, ok := stitchToolRefusal(e); ok {
					return result, data, callErr
				}
				if ce, ok := e.(*stitch.ConflictError); ok {
					return &mcpsdk.CallToolResult{IsError: true}, map[string]any{"error": "revision_conflict", "current_revision": ce.CurrentRevision}, nil
				}
				return nil, nil, e
			}
			return jsonResult(stitchResult(r))
		}
	}
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "stitch_undo", Description: "Undo the latest shared Stitch edit."}, move(false))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "stitch_redo", Description: "Redo the latest shared Stitch edit."}, move(true))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "stitch_wait", Description: "Wait for a project change, then reread authoritative state."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *stitchWaitArgs) (*mcpsdk.CallToolResult, any, error) {
		tok := tokenFrom(ctx)
		if tok == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		id, e := parseUUID(a.ProjectID)
		if e != nil {
			return nil, nil, e
		}
		wake, done := events.Default.Subscribe("stitch_projects_changed")
		defer done()
		timeout := time.Duration(a.TimeoutMS) * time.Millisecond
		if timeout <= 0 || timeout > 30*time.Second {
			timeout = 30 * time.Second
		}
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		st := stitch.NewStore(dbc)
		for {
			x, e := st.Get(ctx, tok.UserID, id)
			if e != nil {
				return nil, nil, e
			}
			if x.Revision > a.AfterRevision {
				return jsonResult(stitchState(x, nil, nil))
			}
			select {
			case <-wake:
			case <-timer.C:
				return jsonResult(stitchState(x, nil, nil))
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			}
		}
	})
	registerStitchForkTool(srv, dbc)
	registerStitchCandidateTool(srv, dbc)
	registerStitchAccessTools(srv, dbc)
}

const stitchInspectDescription = "Inspect an owned stitch project. Returns the document, resolved items, and revision. Times are microseconds. Store.Enable initializes a legacy project that has no canonical document, so the first inspect can write that import. It does not mark a project for review. Optional start_us and end_us filter the result and must be sent together."

func stitchApplyDescription() string {
	return "Use upsert_overlay for overlays and omit font for a random display face on new text layers. Set font to random to pick again. For smart overlays, overlay.kind source_timestamp follows source time across cuts and dead_air counts original source seconds with no detected speaker on the main sequence. Set text for a label and start_us/end_us for visibility. " + "Apply typed operations to an owned stitch project, or set dry_run:true to preview without writes. style_teaser_captions (alias teaser_caption) formats captions for teaser output. Operation batches may expand up to 2000 operations. snap_silence moves trim_segment and insert_segment in and out points onto the nearest quiet gap within snap_max_shift seconds (default 1, the same gaps as the Cut editor). insert_segment does not ripple existing segments; to replace at the same range, remove_segment with ripple:false then insert_segment in one batch. An unknown operation names the valid types. split_edit moves the sound cut between adjacent hard-cut segments: negative delta_us is a J-cut, positive is an L-cut. set_audio_range and lock_audio set or clear one segment's sound range. slip_segment, roll_edit, and slide_segment move picture content, the picture cut, or a clip between its neighbors. upsert_censor_mark and delete_censor_mark bleep a project-timeline range even when the words are not swears. Marks use silence when the project censor mode is silence, a tone otherwise (uploaded-sound mode uses the bed when the segment is not split). " +
		stitchUnitsDescription() + " set_settings patches present keys onto the saved settings and keeps absent keys, including false, 0, and empty string. picture and censor follow that rule. Null picture or censor clears it. Non-empty settings.crop and settings.look JSON are rejected; use settings.picture or segment.look. Operation types: " + stitch.OperationNames() + ". " +
		" Call stitch_effect_catalog for effect presets, duration limits, beat placement and reaction inset recipes. " + stitchOperationExamples() +
		" Extra audio and video tracks mix under and over the sequence. add_track kind audio adds a lane. add_track_clip with an empty track_id places the source on the first audio lane, or creates Music. kind video uses or creates Picture. set_automation parameter volume draws the clip curve in decibels. eq:0 through eq:7 are an 80 Hz low shelf, peaks at 160, 320, 640, 1280, 2560, and 5120 Hz, and a 10240 Hz high shelf. Solo isolates extra lanes of the same kind and does not silence the sequence. Video tracks need a picture. " +
		" title or label names a lane, and title wins. points.time_us may be clip-relative from 0 or project-timeline times inside that clip. eq.gain_db sets the band rest gain, and an explicit 0 is unity. update_segment gain_db, including segment.gain_db, sets the speech level. set_track duck ducks that lane under the sequence. A summary longer than 2000 characters is truncated. fork_stitch_project copies clips, crops, tracks, automation, and markers into a project that can be retimed. stitch_audio_preview returns a signed WAV URL for a short mix. stitch_mix_meter returns LUFS and true peak. " +
		"The same source ranges as another working, queued, approved, scheduled, or published project return existing_work and open_project. An alternate cut returns overlap_needs_override and stop. retryable false is final. A project in review returns in_review. Use return_stitch_from_review to withdraw your own pending submission before editing. For an approved project, use return_stitch_to_review to request another review. An uploaded project stays locked until unlock_uploaded_stitch. The YouTube id and calendar slot stay."
}

func stitchOperationExamples() string {
	return `Example grayscale segment look: {"type":"insert_segment","segment":{"id":"gray","type":"clip","video_id":"VIDEO","clip_id":"","export_job_id":"","start_us":0,"source_in_us":0,"duration_us":2000000,"look":{"preset":"grayscale"}}}. ` +
		`Example first-segment fade: {"type":"insert_segment","segment":{"id":"open","type":"clip","video_id":"VIDEO","clip_id":"","export_job_id":"","start_us":0,"source_in_us":0,"duration_us":4000000,"transition":{"kind":"fade","duration_us":500000}}}. ` +
		`Example music bed: {"type":"add_track","kind":"audio","title":"Music"}. {"type":"add_track_clip","clip":{"video_id":"VIDEO","start_us":0,"source_in_us":0,"duration_us":8000000,"gain_db":-12}}. {"type":"set_automation","target_id":"CLIP","parameter":"volume","points":[{"time_us":0,"value":-18},{"time_us":8000000,"value":-6,"curve":0.4}]}.`
}

func stitchUnitsDescription() string {
	return "Times are microseconds. Overlay and caption x, y, width, and height are canvas pixels. Look sliders use PictureLook ranges: brightness -1 to 1, contrast 0 to 2, saturation 0 to 3, gamma 0.1 to 4, hue -180 to 180, sharpen 0 to 2, blur 0 to 20, vignette 0 to 1.57, vibrance -2 to 2. Transition kinds: " +
		strings.Join(stitch.TransitionKinds(), ", ") + ". fade overlap is duration_us. fade_black overlap is out_us+in_us and each defaults to duration_us. A first segment fade-in does not need overlap. Picture presets: " +
		strings.Join(stitch.PictureLookPresets(), ", ") + "."
}

func operationSettingsRaw(data []byte) ([]json.RawMessage, error) {
	var payload struct {
		Operations []json.RawMessage `json:"operations"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, err
	}
	out := make([]json.RawMessage, len(payload.Operations))
	for i, op := range payload.Operations {
		var fields struct {
			Type     string          `json:"type"`
			Settings json.RawMessage `json:"settings"`
		}
		if len(bytes.TrimSpace(op)) == 0 || bytes.Equal(bytes.TrimSpace(op), []byte("null")) {
			continue
		}
		if err := json.Unmarshal(op, &fields); err != nil {
			return nil, err
		}
		if fields.Type != "set_settings" || len(bytes.TrimSpace(fields.Settings)) == 0 || bytes.Equal(bytes.TrimSpace(fields.Settings), []byte("null")) {
			continue
		}
		out[i] = append(json.RawMessage(nil), fields.Settings...)
	}
	return out, nil
}

// mergeSetSettings replaces each set_settings payload with the presence-aware
// merge so Apply's full replacement keeps keys the caller did not send.
// An earlier set_render_settings in the same batch is included in that merge.
func mergeSetSettings(current stitch.Settings, ops []stitch.Operation, raw []json.RawMessage) ([]stitch.Operation, error) {
	if len(raw) == 0 {
		return ops, nil
	}
	out := append([]stitch.Operation(nil), ops...)
	running := current
	for i := range out {
		switch out[i].Type {
		case "set_render_settings":
			if out[i].Settings != nil {
				running.Format = out[i].Settings.Format
				running.Quality = out[i].Settings.Quality
				running.CaptionMode = out[i].Settings.CaptionMode
			}
		case "set_settings":
			if i >= len(raw) || len(bytes.TrimSpace(raw[i])) == 0 {
				continue
			}
			merged, err := stitch.PatchSettings(running, raw[i])
			if err != nil {
				return nil, err
			}
			out[i].Settings = &merged
			running = merged
		}
	}
	return out, nil
}

const maxEditorSummaryRunes = 2000

func boundEditorSummary(summary string) string {
	runes := []rune(summary)
	if len(runes) <= maxEditorSummaryRunes {
		return summary
	}
	return string(runes[:maxEditorSummaryRunes-1]) + "…"
}

func patchOperationItemSchema(item *jsonschema.Schema) {
	if item == nil || item.Properties == nil {
		return
	}
	if typ := item.Properties["type"]; typ != nil {
		names := make([]string, len(stitch.OperationCatalog))
		for i, info := range stitch.OperationCatalog {
			names[i] = info.Type
		}
		typ.Enum = stringEnum(names)
		typ.Description = "Operation type. The tool description says what each type does."
	}
	describe(item, "bpm", "set_beat_grid places a downbeat at start_us and replaces only sequence beats through end_us (exclusive). Starting BPM, 20 to 400. Use kind clear to remove beats in the range.")
	describe(item, "end_bpm", "Optional final BPM for set_beat_grid. Tempo changes linearly in time. Omit for constant tempo.")
	describe(item, "beats_per_bar", "Beats between downbeats, 1 to 16, default 4.")
	describe(item, "kind", "For upsert_effect use "+strings.Join(stitch.EffectKinds(), ", ")+". For add_track or add_track_clip use audio or video. On set_audio_markers, the marker kind to replace. On snap_to_marker, beat, downbeat, or hit. beat also matches downbeats.")
	describe(item, "length_frames", "Duration at project FPS for upsert_effect. Supply this or end_us. Use 1 for a single-frame flash.")
	describe(item, "track_id", "Lane id for add_track_clip. Empty uses the first audio lane, or the first video lane when kind is video, and creates Music or Picture. On set_audio_markers, limits which markers are replaced.")
	describe(item, "parameter", "set_automation uses volume or eq:0 through eq:7. snap_to_marker uses start or end. upsert_effect accepts beat to place the effect on the nearest saved beat or downbeat.")
	describe(item, "label", "On add_track and set_track, the lane name when title is empty. Title wins. On upsert_censor_mark, the mark name.")
	describe(item, "title", "On add_track and set_track, the lane name. It wins over label.")
	describe(item, "gain_db", "Decibels. update_segment sets the speech level from -60 to 24, and 0 is unity. segment.gain_db is the same value. set_track trims the lane. set_eq sets the band rest gain from -24 to 24. normalize_segments and normalize_track use an explicit gain when it is present.")
	describe(item, "mute", "On set_track, silence that lane. Nil leaves it unchanged. The sequence keeps playing.")
	describe(item, "solo", "On set_track, isolate extra lanes of the same kind. Nil leaves it unchanged. The sequence keeps playing.")
	describe(item, "clear_duck", "On set_track, remove sidechain compression.")
	describe(item, "measured_lufs", "Measured integrated loudness for normalize_segments or normalize_track. Apply does not measure media. Gain becomes -14 minus this value unless gain_db is set.")
	annotateTrackClipSchema(item.Properties["clip"])
	annotateTrackClipSchema(item.Properties["clip_patch"])
	annotateAutomationPoints(item.Properties["points"])
	annotateEQSchema(item.Properties["eq"])
	annotateDuckSchema(item.Properties["duck"])
	annotateMarkersSchema(item.Properties["markers"])
	annotatePictureSchema(item.Properties["look"])
	annotateTransitionSchema(item.Properties["transition"])
	if clearLook := item.Properties["clear_look"]; clearLook != nil {
		clearLook.Description = "On update_segment, drop the segment look so the clip inherits the project picture. A look in the same operation wins."
	}
	if clearTransition := item.Properties["clear_transition"]; clearTransition != nil {
		clearTransition.Description = "On update_segment, remove the segment transition. A transition in the same operation wins."
	}
	if speed := item.Properties["speed"]; speed != nil {
		speed.Description = "On update_segment, playback rate. 0 stores normal speed. Allowed rates are 0.25 to 4. Omitted leaves the rate unchanged."
		setNumberRange(speed, 0, stitch.MaxSegmentSpeed)
	}
	if sourceIn := item.Properties["source_in_us"]; sourceIn != nil {
		sourceIn.Description = "On update_segment, source in-point in microseconds. 0 is a real trim. Omitted leaves the trim unchanged."
	}
	if duration := item.Properties["duration_us"]; duration != nil {
		duration.Description = "On update_segment, segment length in microseconds. Omitted leaves the length unchanged."
	}
	if start := item.Properties["segment_start_us"]; start != nil {
		start.Description = "On update_segment, move this segment to a project time in microseconds. 0 is the project start. Neighbors stay put. start_us on this operation is the same move."
	}
	if seg := item.Properties["segment"]; seg != nil && seg.Properties != nil {
		seg.Properties["legacy"] = &jsonschema.Schema{
			Description:          "Title-card style JSON object. Not a byte array.",
			Types:                []string{"object", "null"},
			AdditionalProperties: &jsonschema.Schema{},
		}
		if speed := seg.Properties["speed"]; speed != nil {
			speed.Description = "Playback rate. 0 means normal speed. Allowed rates are 0.25 to 4."
		}
		annotatePictureSchema(seg.Properties["look"])
		annotateTransitionSchema(seg.Properties["transition"])
		describe(seg, "gain_db", "Speech level in dB from -60 to 24. 0 is unity. update_segment stores this when the top-level gain_db is omitted.")
	}
	if settings := item.Properties["settings"]; settings != nil && settings.Properties != nil {
		// set_settings merges fields by presence, including these nested objects.
		// Keep the generated field types, but don't require a full saved Settings.
		settings.Required = nil
		for _, key := range []string{"picture", "censor", "master"} {
			if nested := settings.Properties[key]; nested != nil {
				nested.Required = nil
			}
		}
		settings.Properties["filter"] = &jsonschema.Schema{
			Description: "Saved filter list as JSON objects, not bytes. Picture looks use picture.",
			Types:       []string{"array", "null"},
			Items:       &jsonschema.Schema{Type: "object", AdditionalProperties: &jsonschema.Schema{}},
		}
		settings.Properties["crop"] = preservedJSONSchema("Preserved crop JSON. Non-empty crop is rejected by the canonical renderer.")
		settings.Properties["look"] = preservedJSONSchema("Preserved look JSON. Non-empty look is rejected. Use picture for the project look and segment.look for a clip.")
		annotatePictureSchema(settings.Properties["picture"])
		if censor := settings.Properties["censor"]; censor != nil {
			censor.Description = "Project censor. On set_settings, omitted censor fields keep their current values. false, 0, and empty string clear a present field."
		}
		if master := settings.Properties["master"]; master != nil {
			master.Description = "Export loudnorm target. Null clears it and restores I=-14, true peak -1 dBTP, and LRA 11. loudness_i 0 and loudness_lra 0 use those defaults. true_peak_db 0 is 0 dBTP."
			describe(master, "loudness_i", "Integrated LUFS from -24 to -5. 0 uses -14.")
			describe(master, "true_peak_db", "Limiter ceiling in dBTP from -3 to 0. 0 is 0 dBTP.")
			describe(master, "loudness_lra", "Loudness range from 1 to 20. 0 uses 11.")
		}
	}
	annotateCanvasPixels(item.Properties["overlay"], "x", "y", "width", "height")
	if overlay := item.Properties["overlay"]; overlay != nil {
		overlay.Required = slices.DeleteFunc(overlay.Required, func(key string) bool { return key == "font" })
		describe(overlay, "font", "Installed family or random. Omit to pick a display font for new text layers or preserve the current font on edits. Set random again to pick a different family. The saved overlay contains the resolved family.")
	}
	if caption := item.Properties["caption"]; caption != nil && caption.Properties != nil {
		annotateCanvasPixels(caption.Properties["style"], "x", "y")
	}
}

func describe(item *jsonschema.Schema, name, text string) {
	if item == nil || item.Properties == nil || item.Properties[name] == nil {
		return
	}
	item.Properties[name].Description = text
}

func annotateTrackClipSchema(s *jsonschema.Schema) {
	if s == nil {
		return
	}
	s.Description = "A source placed on an extra lane. Times are microseconds. width and height of 0 fill the frame. opacity 0 is fully visible."
	describe(s, "video_id", "Source video id.")
	describe(s, "start_us", "Project-timeline start in microseconds. 0 places the clip at the beginning.")
	describe(s, "source_in_us", "Source in-point in microseconds.")
	describe(s, "duration_us", "Clip length in microseconds.")
	describe(s, "gain_db", "Clip trim in dB from -60 to 24. 0 is unity.")
	annotateAutomationPoints(s.Properties["volume"])
	annotateEQSchema(s.Properties["eq"])
}

func annotateAutomationPoints(s *jsonschema.Schema) {
	if s == nil {
		return
	}
	s.Description = "Breakpoint curve. time_us may be clip-relative from 0, or a project-timeline time inside the clip. Timeline times are stored clip-relative. curve from -1 to 1 bends the span: 0 is straight, positive bows up, negative bows down."
	point := s.Items
	if point == nil {
		return
	}
	describe(point, "time_us", "Microseconds. Clip-relative from 0, or a project-timeline time inside the clip.")
	describe(point, "value", "Decibels. Volume is -60 to 24. An EQ band is -24 to 24.")
	describe(point, "curve", "Bend toward the next point, from -1 to 1. 0 is a straight line.")
}

func annotateEQSchema(s *jsonschema.Schema) {
	if s == nil {
		return
	}
	s.Description = "One equalizer band on set_eq, or the eight-band equalizer on a clip. eq.gain_db sets the rest gain and clears that band's curve. An explicit 0 is unity."
	target := s
	if s.Items != nil && (s.Properties == nil || s.Properties["type"] == nil) {
		target = s.Items
	}
	describe(target, "type", "lowshelf, peaking, or highshelf.")
	describe(target, "freq", "Center or corner frequency in Hz, from 20 to 20000. 0 keeps the current value.")
	describe(target, "q", "Bandwidth from 0.1 to 10. 0 keeps the current value.")
	describe(target, "gain_db", "Rest gain in dB from -24 to 24. An explicit 0 is unity and clears the band curve.")
	if s.Properties != nil && s.Properties["bands"] != nil {
		annotateEQSchema(s.Properties["bands"])
		s.Properties["bands"].Description = "Eight bands. Defaults are an 80 Hz low shelf, peaks at 160, 320, 640, 1280, 2560, and 5120 Hz, and a 10240 Hz high shelf."
	}
}

func annotateDuckSchema(s *jsonschema.Schema) {
	if s == nil {
		return
	}
	s.Description = "Sidechain compression under the sequence. from must be sequence. threshold_db is -60 to 0. depth_db is 0.5 to 36 and becomes an export ratio of 10^(depth/20). attack_ms defaults to 10. release_ms defaults to 200."
	describe(s, "from", "Key source. Only sequence is accepted.")
	describe(s, "threshold_db", "Sidechain threshold in dB, from -60 to 0.")
	describe(s, "depth_db", "How far the lane drops, in dB, from 0.5 to 36. The export ratio is 10^(depth/20).")
	describe(s, "attack_ms", "Attack in milliseconds, from 1 to 200. 0 uses 10.")
	describe(s, "release_ms", "Release in milliseconds, from 10 to 2000. 0 uses 200.")
}

func annotateMarkersSchema(s *jsonschema.Schema) {
	if s == nil {
		return
	}
	s.Description = "Audio markers on the project timeline. kind is beat, downbeat, hit, loudness, or section. Loudness value is dBFS, not LUFS."
	if s.Items == nil {
		return
	}
	describe(s.Items, "kind", "beat, downbeat, hit, loudness, or section.")
	describe(s.Items, "time_us", "Project-timeline time in microseconds.")
	describe(s.Items, "value", "BPM on a beat, or dBFS on a loudness marker.")
	describe(s.Items, "track_id", "Lane id. Empty means the sequence.")
}

func preservedJSONSchema(desc string) *jsonschema.Schema {
	return &jsonschema.Schema{
		Description:          desc,
		Types:                []string{"object", "null"},
		AdditionalProperties: &jsonschema.Schema{},
	}
}

func annotatePictureSchema(s *jsonschema.Schema) {
	if s == nil || s.Properties == nil {
		return
	}
	s.Description = "Picture look. Presets: " + strings.Join(stitch.PictureLookPresets(), ", ") + ". An empty preset is none. Sliders: brightness -1 to 1, contrast 0 to 2, saturation 0 to 3, gamma 0.1 to 4, hue -180 to 180, sharpen 0 to 2, blur 0 to 20, vignette 0 to 1.57, vibrance -2 to 2."
	if preset := s.Properties["preset"]; preset != nil {
		preset.Enum = stringEnum(picturePresetEnum())
		preset.Description = "PictureLookPresets: " + strings.Join(stitch.PictureLookPresets(), ", ") + ". Store none as an empty preset."
	}
	setNumberRange(s.Properties["brightness"], -1, 1)
	setNumberRange(s.Properties["contrast"], 0, 2)
	setNumberRange(s.Properties["saturation"], 0, 3)
	setNumberRange(s.Properties["gamma"], 0.1, 4)
	setNumberRange(s.Properties["hue"], -180, 180)
	setNumberRange(s.Properties["sharpen"], 0, 2)
	setNumberRange(s.Properties["blur"], 0, 20)
	setNumberRange(s.Properties["vignette"], 0, 1.57)
	setNumberRange(s.Properties["vibrance"], -2, 2)
}

func picturePresetEnum() []string {
	out := []string{""}
	for _, name := range stitch.PictureLookPresets() {
		if name == "none" {
			continue
		}
		out = append(out, name)
	}
	return out
}

func annotateTransitionSchema(s *jsonschema.Schema) {
	if s == nil || s.Properties == nil {
		return
	}
	s.Description = "Transition. Times are microseconds. fade overlap is duration_us. fade_black overlap is out_us+in_us; each defaults to duration_us. A first segment fade-in does not need overlap."
	if kind := s.Properties["kind"]; kind != nil {
		kind.Enum = stringEnum(stitch.TransitionKinds())
		kind.Description = "TransitionKinds: " + strings.Join(stitch.TransitionKinds(), ", ") + "."
	}
	if duration := s.Properties["duration_us"]; duration != nil {
		duration.Description = "Microseconds. fade overlap length. fade_black uses this when out_us or in_us is 0."
	}
	if out := s.Properties["out_us"]; out != nil {
		out.Description = "Microseconds fade_black spends fading to black. 0 uses duration_us. fade ignores it. A first segment cannot set out_us."
	}
	if in := s.Properties["in_us"]; in != nil {
		in.Description = "Microseconds fade_black spends fading up from black. 0 uses duration_us. fade ignores it."
	}
}

func annotateCanvasPixels(s *jsonschema.Schema, names ...string) {
	if s == nil || s.Properties == nil {
		return
	}
	for _, name := range names {
		if prop := s.Properties[name]; prop != nil {
			prop.Description = "Canvas pixels."
		}
	}
}

func setNumberRange(s *jsonschema.Schema, min, max float64) {
	if s == nil {
		return
	}
	s.Minimum = &min
	s.Maximum = &max
}

func stringEnum(values []string) []any {
	out := make([]any, len(values))
	for i, value := range values {
		out[i] = value
	}
	return out
}

func stitchState(x stitch.Snapshot, start, end *int64) map[string]any {
	segments := stitch.Resolve(x.Document)
	captions := stitch.ResolvedCaptions(x.Document)
	overlays := append([]stitch.Overlay(nil), x.Document.Overlays...)
	if start != nil {
		filtered := segments[:0]
		for _, s := range segments {
			if s.EndUS > *start && s.Segment.StartUS < *end {
				filtered = append(filtered, s)
			}
		}
		segments = filtered
		filteredCaps := captions[:0]
		for _, c := range captions {
			if c.EndUS > *start && c.StartUS < *end {
				filteredCaps = append(filteredCaps, c)
			}
		}
		captions = filteredCaps
		filteredOverlays := overlays[:0]
		for _, o := range overlays {
			if o.EndUS > *start && o.StartUS < *end {
				filteredOverlays = append(filteredOverlays, o)
			}
		}
		overlays = filteredOverlays
	}
	matchingIDs := []string{}
	for _, s := range segments {
		matchingIDs = append(matchingIDs, s.Segment.ID)
	}
	for _, c := range captions {
		matchingIDs = append(matchingIDs, c.ID)
	}
	for _, o := range overlays {
		matchingIDs = append(matchingIDs, o.ID)
	}
	effects := []ffmpeg.TimedEffect{}
	for _, effect := range x.Document.Effects {
		if start == nil || (effect.EndUS > *start && effect.StartUS < *end) {
			effects = append(effects, effect)
			matchingIDs = append(matchingIDs, effect.ID)
		}
	}
	return map[string]any{"id": x.ID, "enabled": x.Enabled, "revision": x.Revision, "document": x.Document, "resolved": segments, "resolved_captions": captions, "overlays": overlays, "effects": effects, "matching_ids": matchingIDs}
}

func stitchResult(r stitch.Result) map[string]any {
	out := stitchState(r.Snapshot, nil, nil)
	out["changed_ids"] = r.ChangedIDs
	out["edit_id"] = r.EditID
	out["summary"] = r.Summary
	return out
}
