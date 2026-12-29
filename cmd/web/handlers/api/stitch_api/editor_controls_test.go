package stitch_api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestEffectFormPlacesFramesAtSavedBeat(t *testing.T) {
	d := stitch.Document{Version: 1, Width: 1920, Height: 1080, FPS: 30, Segments: []stitch.Segment{{ID: "s", Type: "video", DurationUS: 3_000_000}}, AudioMarkers: []stitch.AudioMarker{{ID: "beat", Kind: "beat", TimeUS: 1_000_000}}}
	values := url.Values{"expected_revision": {"1"}, "action": {"upsert_effect"}, "kind": {"punch_in"}, "start_us": {"1050000"}, "length_frames": {"6"}, "parameter": {"beat"}}
	c := settingsContext(t, values)
	var signals editorSignals
	if err := editorReadSignals(c, &signals); err != nil {
		t.Fatal(err)
	}
	op, _, err := editorFormOperation(c, signals, stitch.Snapshot{Document: d})
	if err != nil {
		t.Fatal(err)
	}
	doc, _, err := stitch.Apply(d, []stitch.Operation{op})
	if err != nil || len(doc.Effects) != 1 || doc.Effects[0].StartUS != 1_000_000 || doc.Effects[0].EndUS != 1_200_000 {
		t.Fatal(doc.Effects, err)
	}
	var markup bytes.Buffer
	if err := templates.StitchEffects("project", 2, doc, false).Render(context.Background(), &markup); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(markup.String(), "data-effect-preview") || !strings.Contains(markup.String(), "data-project-playhead") {
		t.Fatal(markup.String())
	}
}

func TestEditorSettingsFormPersistsSilenceCensorChoice(t *testing.T) {
	values := url.Values{
		"quality": {"high"}, "format": {"mp4"}, "background": {""}, "caption_mode": {"none"}, "caption_font": {""}, "audio_gain": {"0"},
		"censor_choice": {"silence"}, "censor_mask": {"asterisks"}, "censor_moderate": {"true"}, "censor_mild": {"false"},
		"censor_extra": {""}, "censor_allow": {""}, "censor_pad_ms": {"0"}, "censor_tone_hz": {"1000"}, "censor_clip": {""},
	}
	req := httptest.NewRequest("POST", "/", strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if err := req.ParseForm(); err != nil {
		t.Fatal(err)
	}
	c := echo.New().NewContext(req, httptest.NewRecorder())
	op, _, err := editorFormOperation(c, editorSignals{Action: "set_settings"}, stitch.Snapshot{})
	if err != nil {
		t.Fatal(err)
	}
	if op.Type != "set_settings" || op.Settings == nil || op.Settings.Censor == nil {
		t.Fatalf("settings operation = %+v", op)
	}
	if !op.Settings.Censor.Enabled || !op.Settings.Censor.Moderate || op.Settings.Censor.Mode != "silence" || op.Settings.Censor.PadMS != 0 {
		t.Fatalf("saved censor choice = %+v", op.Settings.Censor)
	}
	base := stitch.Document{Version: stitch.CurrentVersion, FPS: 30, Width: 1920, Height: 1080}
	document, _, err := stitch.Apply(base, []stitch.Operation{op})
	if err != nil {
		t.Fatal(err)
	}
	serialized, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	var reloaded stitch.Document
	if err := json.Unmarshal(serialized, &reloaded); err != nil {
		t.Fatal(err)
	}
	runtimeTone := censor.Options{Enabled: true, Mode: "tone", Mask: "asterisks", PadMS: 50, ToneHz: 1000}
	resolved, err := stitch.ResolveProjectCensorSettings(reloaded.Settings.Censor, nil, &runtimeTone)
	if err != nil {
		t.Fatal(err)
	}
	if resolved == nil || resolved.Mode != "silence" || resolved.PadMS != 0 {
		t.Fatalf("reloaded project censor = %+v; want saved silence with zero pad", resolved)
	}
	var summary bytes.Buffer
	if err := templates.StitchEditorCensorSummary(stitch.Snapshot{Document: reloaded}, `{"enabled":true,"mode":"tone"}`).Render(context.Background(), &summary); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(summary.String(), `id="stitch-export-censor-summary"`) || !strings.Contains(summary.String(), "Censor: Silence") {
		t.Fatalf("saved export summary did not update to Silence: %s", summary.String())
	}
}

func TestEditorSettingsFormSavesGrayscaleLook(t *testing.T) {
	values := url.Values{
		"quality": {"high"}, "format": {"mp4"}, "background": {""}, "caption_mode": {"none"}, "caption_font": {""}, "audio_gain": {"0"},
		"censor_choice":   {"default"},
		"look_preset":     {"grayscale"},
		"look_brightness": {"0"},
		"look_contrast":   {"1"},
		"look_saturation": {"1"},
		"look_gamma":      {"1"},
		"look_hue":        {"0"},
		"look_sharpen":    {"0"},
		"look_blur":       {"0"},
		"look_vignette":   {"0"},
		"look_vibrance":   {"0"},
		"look_extra":      {"gblur=sigma=0.4"},
	}
	op := settingsOp(t, values, stitch.Snapshot{})
	if op.Settings.Picture == nil || op.Settings.Picture.Preset != "grayscale" || op.Settings.Picture.Extra != "gblur=sigma=0.4" {
		t.Fatalf("saved look = %+v", op.Settings.Picture)
	}
	base := stitch.Document{Version: stitch.CurrentVersion, FPS: 30, Width: 1920, Height: 1080}
	document, _, err := stitch.Apply(base, []stitch.Operation{op})
	if err != nil {
		t.Fatal(err)
	}
	if document.Settings.Picture == nil || document.Settings.Picture.Preset != "grayscale" {
		t.Fatalf("applied look = %+v", document.Settings.Picture)
	}
	values.Set("look_extra", "movie=file.mp4")
	if _, _, err = editorFormOperation(settingsContext(t, values), editorSignals{Action: "set_settings"}, stitch.Snapshot{}); err == nil || !strings.Contains(err.Error(), "movie") {
		t.Fatalf("unsafe chain error = %v", err)
	}
	kept := settingsOp(t, url.Values{
		"quality": {"high"}, "format": {"mp4"}, "background": {""}, "caption_mode": {"none"}, "caption_font": {""}, "audio_gain": {"0"},
		"censor_choice": {"default"},
	}, stitch.Snapshot{Document: stitch.Document{Settings: stitch.Settings{Picture: &stitch.PictureLook{Preset: "sepia"}}}})
	if kept.Settings.Picture == nil || kept.Settings.Picture.Preset != "sepia" {
		t.Fatalf("look fields were cleared: %+v", kept.Settings.Picture)
	}
}

func settingsOp(t *testing.T, values url.Values, snapshot stitch.Snapshot) stitch.Operation {
	t.Helper()
	op, _, err := editorFormOperation(settingsContext(t, values), editorSignals{Action: "set_settings"}, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if op.Type != "set_settings" || op.Settings == nil {
		t.Fatalf("settings operation = %+v", op)
	}
	return op
}

func settingsContext(t *testing.T, values url.Values) echo.Context {
	t.Helper()
	req := httptest.NewRequest("POST", "/", strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if err := req.ParseForm(); err != nil {
		t.Fatal(err)
	}
	return echo.New().NewContext(req, httptest.NewRecorder())
}

func TestRenderRequestDecodesOuterFieldsAndExplicitHighlightOff(t *testing.T) {
	var req renderRequest
	if err := json.Unmarshal([]byte(`{"revision":7,"operation_key":"key","format":"webm","word_highlight":false}`), &req); err != nil {
		t.Fatal(err)
	}
	if req.ExpectedRevision == nil || *req.ExpectedRevision != 7 || req.OperationKey != "key" || req.Format != "webm" {
		t.Fatalf("outer render request fields were lost: %+v", req)
	}
	opts := req.options()
	if !opts.WordHighlightSet || opts.WordHighlight {
		t.Fatalf("explicit false highlight was not preserved: %+v", opts)
	}
}

func TestEditorRequestPreservesCaptionPositionPresenceLikeMCP(t *testing.T) {
	raw := []byte(`{"expected_revision":1,"operation_key":"key","summary":"style","operations":[{"type":"upsert_caption","caption":{"id":"origin","text":"at origin","style":{"x":0,"y":0}}},{"type":"upsert_caption","caption":{"id":"legacy","text":"default","style":{}}},{"type":"upsert_caption","caption":{"id":"opt-out","text":"default","style":{"x":0,"y":0,"position_set":false}}},{"type":"upsert_caption","caption":{"id":"nulls","text":"default","style":{"x":null,"y":null}}}]}`)
	var request editorRequest
	if err := json.Unmarshal(raw, &request); err != nil {
		t.Fatal(err)
	}
	got := make([]bool, len(request.Operations))
	for i, operation := range request.Operations {
		if operation.Caption == nil {
			t.Fatalf("operation %d lost caption", i)
		}
		got[i] = operation.Caption.Style.PositionSet
	}
	want := []bool{true, false, false, false}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("position presence = %v, want %v", got, want)
	}
	if err := json.Unmarshal([]byte(`{"unexpected":true}`), &request); err == nil {
		t.Fatal("editor request accepted an unknown field")
	}
}

func TestUpdateCaptionSecondsTimingConvertsAndPreservesOmittedValues(t *testing.T) {
	snapshot := stitch.Snapshot{Document: stitch.Document{Captions: []stitch.Caption{{ID: "cap", Text: "before", StartUS: 1_000_000, EndUS: 2_000_000}}}}
	values := url.Values{"caption_start_seconds": {"1.234567"}, "caption_end_seconds": {"2.5"}}
	req := httptest.NewRequest("POST", "/", strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if err := req.ParseForm(); err != nil {
		t.Fatal(err)
	}
	op, _, err := editorFormOperation(echo.New().NewContext(req, httptest.NewRecorder()), editorSignals{Action: "update_caption", TargetID: "cap", Text: "edited"}, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if op.Caption == nil || op.Caption.StartUS != 1_234_567 || op.Caption.EndUS != 2_500_000 {
		t.Fatalf("caption timing = %+v", op.Caption)
	}
	request := httptest.NewRequest("POST", "/", strings.NewReader(""))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if err := request.ParseForm(); err != nil {
		t.Fatal(err)
	}
	op, _, err = editorFormOperation(echo.New().NewContext(request, httptest.NewRecorder()), editorSignals{Action: "update_caption", TargetID: "cap", Text: "edited"}, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if op.Caption == nil || op.Caption.StartUS != 1_000_000 || op.Caption.EndUS != 2_000_000 {
		t.Fatalf("omitted caption timing was not preserved: %+v", op.Caption)
	}
}

func TestCaptionStyleFormPreservesExplicitOriginPosition(t *testing.T) {
	values := url.Values{
		"style_x": {"0"}, "style_y": {"0"}, "style_font_size": {"48"}, "style_outline_width": {"0"},
		"style_bold": {"true"}, "style_italic": {"false"}, "style_word_highlight": {"false"},
		"style_safe_area": {"false"}, "style_uppercase": {"false"}, "style_max_lines": {"0"}, "style_max_chars": {"0"},
		"style_letter_spacing": {"0"}, "style_line_height": {"0"}, "style_chunk_words": {"0"},
		"style_shadow_blur": {"0"}, "style_shadow_dx": {"0"}, "style_shadow_dy": {"0"},
	}
	req := httptest.NewRequest("POST", "/", strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if err := req.ParseForm(); err != nil {
		t.Fatal(err)
	}
	snapshot := stitch.Snapshot{Document: stitch.Document{Captions: []stitch.Caption{{ID: "cap", StartUS: 0, EndUS: 1_000_000}}}}
	op, _, err := editorFormOperation(echo.New().NewContext(req, httptest.NewRecorder()), editorSignals{Action: "update_caption_style", TargetID: "cap"}, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if op.Caption == nil || !op.Caption.Style.PositionSet || op.Caption.Style.X != 0 || op.Caption.Style.Y != 0 {
		t.Fatalf("explicit origin was not represented: %+v", op.Caption)
	}
	legacyValues := url.Values{}
	for key, items := range values {
		legacyValues[key] = append([]string(nil), items...)
	}
	legacyValues.Set("style_position_set", "false")
	legacyReq := httptest.NewRequest("POST", "/", strings.NewReader(legacyValues.Encode()))
	legacyReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if err := legacyReq.ParseForm(); err != nil {
		t.Fatal(err)
	}
	legacyOp, _, err := editorFormOperation(echo.New().NewContext(legacyReq, httptest.NewRecorder()), editorSignals{Action: "update_caption_style", TargetID: "cap"}, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if legacyOp.Caption == nil || legacyOp.Caption.Style.PositionSet {
		t.Fatalf("font-only form lost the legacy position default: %+v", legacyOp.Caption)
	}
}

func TestEditorOperationUsesMicrosecondTrimOffsets(t *testing.T) {
	op, _, err := editorOperation(editorSignals{Action: "trim_segment", TargetID: "segment", StartSeconds: 1.234567, EndSeconds: 3.000001})
	if err != nil {
		t.Fatal(err)
	}
	if op.Type != "trim_segment" || op.TargetID != "segment" || op.StartUS != 1_234_567 || op.EndUS != 3_000_001 {
		t.Fatalf("unexpected trim operation: %#v", op)
	}
}

func TestEditorOperationMapsLayoutScalars(t *testing.T) {
	op, _, err := editorOperation(editorSignals{
		Action: "set_segment_layout", TargetID: "segment", LayoutMode: stitch.TeaserLayoutTwoSpeakers, LayoutSplit: "60/40",
		Crop0X: 0.1, Crop0Y: 0.2, Crop0Width: 0.3, Crop0Height: 0.4,
		Crop1X: 0.5, Crop1Y: 0.6, Crop1Width: 0.3, Crop1Height: 0.4,
	})
	if err != nil {
		t.Fatal(err)
	}
	if op.Type != "set_segment_layout" || op.Layout == nil || op.Layout.Mode != stitch.TeaserLayoutTwoSpeakers || len(op.Layout.Crops) != 2 || op.Layout.Crops[1].X != 0.5 {
		t.Fatalf("unexpected layout operation: %#v", op)
	}
}

func TestEditorOperationMapsThreeScreenHostCrops(t *testing.T) {
	op, _, err := editorOperation(editorSignals{Action: "set_segment_layout", TargetID: "segment", LayoutMode: stitch.TeaserLayoutScreenHosts, LayoutSplit: "60/40", Crop0Width: .4, Crop1Width: .4, Crop2X: .4, Crop2Width: .6, Crop2Height: 1})
	if err != nil {
		t.Fatal(err)
	}
	if op.Layout == nil || len(op.Layout.Crops) != 3 || op.Layout.Crops[2].X != .4 || op.Layout.Crops[2].Width != .6 {
		t.Fatalf("third screen-host pane was not mapped: %#v", op.Layout)
	}
}

func TestEditorOperationMapsTracks(t *testing.T) {
	gain := -12.0
	mute := true
	add, _, err := editorOperation(editorSignals{Action: "add_track", Kind: "audio", Text: "Music"})
	if err != nil || add.Type != "add_track" || add.Kind != "audio" || add.Title != "Music" {
		t.Fatalf("add track %#v %v", add, err)
	}
	place, _, err := editorOperation(editorSignals{Action: "add_track_clip", VideoID: "song", SourceInUS: 10, DurationUS: 20, TrackID: "music"})
	if err != nil || place.Type != "add_track_clip" || place.Clip == nil || place.Clip.VideoID != "song" || place.Clip.StartUS != 0 || place.TrackID != "music" {
		t.Fatalf("place %#v %v", place, err)
	}
	auto, _, err := editorOperation(editorSignals{Action: "set_automation", TargetID: "clip", Parameter: "eq:0", Automation: `[{"time_us":0,"value":-3}]`})
	if err != nil || auto.Type != "set_automation" || auto.Parameter != "eq:0" || len(auto.Points) != 1 || auto.Points[0].Value != -3 {
		t.Fatalf("automation %#v %v", auto, err)
	}
	eq, _, err := editorOperation(editorSignals{Action: "set_eq", TargetID: "clip", Parameter: "eq:1", GainDB: &gain})
	if err != nil || eq.Type != "set_eq" || eq.GainDB == nil || *eq.GainDB != -12 {
		t.Fatalf("eq %#v %v", eq, err)
	}
	set, _, err := editorOperation(editorSignals{Action: "set_track", TargetID: "music", Mute: &mute})
	if err != nil || set.Type != "set_track" || set.Mute == nil || !*set.Mute || set.GainDB != nil {
		t.Fatalf("set track %#v %v", set, err)
	}
}

func TestEditorOperationMapsSourceAdd(t *testing.T) {
	op, _, err := editorOperation(editorSignals{Action: "add_source", SourceType: "clip", SourceID: "clip-id", VideoID: "video-id", SourceInUS: 123, DurationUS: 456})
	if err != nil {
		t.Fatal(err)
	}
	if op.Type != "insert_segment" || op.Segment == nil || op.Segment.Type != "clip" || op.Segment.ClipID != "clip-id" || op.Segment.VideoID != "video-id" || op.Segment.SourceInUS != 123 || op.Segment.DurationUS != 456 {
		t.Fatalf("unexpected source insertion: %#v", op)
	}
}

func TestEditorAppendSourceStartsAfterLatestSegmentEnd(t *testing.T) {
	document := stitch.Document{Segments: []stitch.Segment{{StartUS: 0, DurationUS: 5_000_000}, {StartUS: 8_000_000, DurationUS: 3_000_000}}}
	segment := &stitch.Segment{DurationUS: 2_000_000}
	editorAppendStart(document, segment)
	if segment.StartUS != 11_000_000 {
		t.Fatalf("source should append after latest segment, got %d", segment.StartUS)
	}
	document.Segments = append(document.Segments, *segment)
	second := &stitch.Segment{DurationUS: 1_000_000}
	editorAppendStart(document, second)
	if second.StartUS != 13_000_000 {
		t.Fatalf("second source should append sequentially, got %d", second.StartUS)
	}
}

func TestEditorOperationMapsSplitEditsAndBleeps(t *testing.T) {
	j, summary, err := editorOperation(editorSignals{Action: "split_edit_j", TargetID: "a", SplitSeconds: 0.25})
	if err != nil || summary != "J-cut" || j.Type != "split_edit" || j.DeltaUS != -250_000 {
		t.Fatalf("j-cut %#v %s %v", j, summary, err)
	}
	l, _, err := editorOperation(editorSignals{Action: "split_edit_l", TargetID: "a", DeltaUS: 250_000})
	if err != nil || l.DeltaUS != 250_000 {
		t.Fatalf("l-cut %#v %v", l, err)
	}
	sound, _, err := editorOperation(editorSignals{Action: "set_audio_range", TargetID: "a", StartSeconds: 1.5, EndSeconds: 4})
	if err != nil || sound.StartUS != 1_500_000 || sound.EndUS != 4_000_000 {
		t.Fatalf("sound %#v %v", sound, err)
	}
	bleep, _, err := editorOperation(editorSignals{Action: "upsert_censor_mark", StartSeconds: 2, EndSeconds: 2.4, Text: "hello"})
	if err != nil || bleep.Type != "upsert_censor_mark" || bleep.Label != "hello" || bleep.StartUS != 2_000_000 || bleep.EndUS != 2_400_000 {
		t.Fatalf("bleep %#v %v", bleep, err)
	}
	slip, _, err := editorOperation(editorSignals{Action: "slip_segment", TargetID: "a", SplitSeconds: -0.5})
	if err != nil || slip.DeltaUS != -500_000 {
		t.Fatalf("slip %#v %v", slip, err)
	}
}

func TestEditorOperationRejectsUnknownAction(t *testing.T) {
	if _, _, err := editorOperation(editorSignals{Action: "render_document_in_javascript"}); err == nil {
		t.Fatal("expected unknown editor action to fail")
	}
}

func TestEditorOperationMapsTimelineAndCanvasActions(t *testing.T) {
	reorder, _, err := editorOperation(editorSignals{Action: "reorder_segments", TargetID: "seg-c", BeforeID: "seg-b"})
	if err != nil || reorder.Type != "reorder_segments" || reorder.TargetID != "seg-c" || reorder.BeforeID != "seg-b" {
		t.Fatalf("unexpected reorder: %#v err=%v", reorder, err)
	}
	canvas, _, err := editorOperation(editorSignals{Action: "set_canvas", Width: 1920, Height: 1080})
	if err != nil || canvas.Type != "set_canvas" || canvas.Width != 1920 || canvas.Height != 1080 {
		t.Fatalf("unexpected canvas operation: %#v err=%v", canvas, err)
	}
}

func TestEditorOperationMapsMultiRemoveAndRipple(t *testing.T) {
	ripple := true
	op, _, err := editorOperation(editorSignals{Action: "remove_segment", IDs: " first,second ,, third ", Ripple: &ripple})
	if err != nil || op.Type != "remove_segment" || strings.Join(op.IDs, ",") != "first,second,third" || op.Ripple == nil || !*op.Ripple {
		t.Fatalf("unexpected multi-remove operation: %#v err=%v", op, err)
	}
	legacy, _, err := editorOperation(editorSignals{Action: "remove_segment", TargetID: "one"})
	if err != nil || legacy.TargetID != "one" || legacy.Ripple != nil {
		t.Fatalf("omitted ripple must retain core default: %#v err=%v", legacy, err)
	}
}

func TestEditorExportSettingsRetriesPersistedRevision(t *testing.T) {
	selected := stitch.Settings{Format: "mp4", Quality: "high", CaptionMode: "burn"}
	// The first request saved r+1 before its response was lost. A retry carrying
	// r must replay the same idempotent settings commit even though values match.
	if !editorExportSettingsNeedCommit(6, 5, selected, selected) {
		t.Fatal("stale expected revision must attempt the idempotent save replay")
	}
	if editorExportSettingsNeedCommit(5, 5, selected, selected) {
		t.Fatal("identical settings at the current revision should not create a revision")
	}
	changed := selected
	changed.CaptionMode = "none"
	if !editorExportSettingsNeedCommit(5, 5, selected, changed) {
		t.Fatal("changed export setting should be persisted before queue")
	}
}

func TestEditorExportQueueFailureOnlyRenewsForDefiniteUnqueuedOperation(t *testing.T) {
	if !editorExportQueueFailureCanRenewToken(stitch.ErrIdempotency, true, true, nil) {
		t.Fatal("an idempotency mismatch must offer a fresh key for an explicit new export")
	}
	if editorExportQueueFailureCanRenewToken(context.DeadlineExceeded, true, true, nil) {
		t.Fatal("a failed replay of an existing operation must retain its key")
	}
	if editorExportQueueFailureCanRenewToken(context.DeadlineExceeded, false, true, nil) {
		t.Fatal("an operation found after the error may already have committed and must retain its key")
	}
	if !editorExportQueueFailureCanRenewToken(context.DeadlineExceeded, false, false, nil) {
		t.Fatal("a successful lookup proving no job exists must allow a fresh operation key")
	}
	if editorExportQueueFailureCanRenewToken(context.DeadlineExceeded, false, false, context.DeadlineExceeded) {
		t.Fatal("an inconclusive lookup must retain the idempotency key")
	}
}
