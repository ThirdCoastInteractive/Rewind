package mcp

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestBoundEditorSummaryTruncatesInsteadOfRejecting(t *testing.T) {
	rev := int64(1)
	long := strings.Repeat("é", 2400)
	if err := validateEditorRequest("key", long, &rev, 1); err != nil {
		t.Fatal(err)
	}
	got := boundEditorSummary(long)
	if n := len([]rune(got)); n != 2000 {
		t.Fatalf("runes %d", n)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("suffix %q", got[len(got)-8:])
	}
}

func TestValidateEditorRequestUsesExpandedOperationLimit(t *testing.T) {
	rev := int64(1)
	if err := validateEditorRequest("key", "summary", &rev, stitch.MaxExpandedOps); err != nil {
		t.Fatalf("shared max operation count rejected: %v", err)
	}
	if err := validateEditorRequest("key", "summary", &rev, stitch.MaxExpandedOps+1); err == nil {
		t.Fatal("operation count above shared limit was accepted")
	}
}

func TestStitchApplyJSONPreservesExplicitOriginCoordinates(t *testing.T) {
	var args stitchApplyArgs
	raw := []byte(`{"operations":[{"type":"upsert_caption","caption":{"id":"origin","text":"at origin","style":{"x":0,"y":0}}},{"type":"upsert_caption","caption":{"id":"legacy","text":"default","style":{}}},{"type":"upsert_caption","caption":{"id":"opt-out","text":"default","style":{"x":0,"y":0,"position_set":false}}},{"type":"upsert_caption","caption":{"id":"nulls","text":"default","style":{"x":null,"y":null}}}]}`)
	if err := json.Unmarshal(raw, &args); err != nil {
		t.Fatal(err)
	}
	if len(args.Operations) != 4 || args.Operations[0].Caption == nil || args.Operations[1].Caption == nil || args.Operations[2].Caption == nil || args.Operations[3].Caption == nil {
		t.Fatalf("operations did not decode: %+v", args.Operations)
	}
	if !args.Operations[0].Caption.Style.PositionSet {
		t.Fatal("explicit zero coordinates did not set PositionSet")
	}
	if args.Operations[1].Caption.Style.PositionSet {
		t.Fatal("omitted coordinates unexpectedly set PositionSet")
	}
	if args.Operations[2].Caption.Style.PositionSet {
		t.Fatal("explicit position_set:false was overridden")
	}
	if args.Operations[3].Caption.Style.PositionSet {
		t.Fatal("null coordinates unexpectedly set PositionSet")
	}
}

func TestStitchOverlayFontSchema(t *testing.T) {
	item := stitchApplyInputSchema().Properties["operations"].Items
	overlay := schemaProp(t, item, "overlay")
	for _, key := range overlay.Required {
		if key == "font" {
			t.Fatal("font should be optional for upsert_overlay")
		}
	}
	if !strings.Contains(schemaProp(t, overlay, "font").Description, "random") {
		t.Fatal("agents need the random font instruction")
	}
}

func TestStitchApplyInputSchemaTypes(t *testing.T) {
	schema := stitchApplyInputSchema()
	if _, err := schema.Resolve(nil); err != nil {
		t.Fatal(err)
	}
	item := schema.Properties["operations"]
	if item == nil || item.Items == nil {
		t.Fatal("operations item schema missing")
	}
	picture := schemaProp(t, item.Items, "settings", "picture")
	look := schemaProp(t, item.Items, "segment", "look")
	overlayX := schemaProp(t, item.Items, "overlay", "x")
	speed := schemaProp(t, item.Items, "segment", "speed")
	outUS := schemaProp(t, item.Items, "segment", "transition", "out_us")
	inUS := schemaProp(t, item.Items, "segment", "transition", "in_us")
	kind := schemaProp(t, item.Items, "segment", "transition", "kind")
	preset := schemaProp(t, picture, "preset")
	for _, field := range []struct {
		name string
		s    *jsonschema.Schema
	}{
		{"settings.picture", picture},
		{"segment.look", look},
		{"settings.filter", schemaProp(t, item.Items, "settings", "filter")},
		{"settings.crop", schemaProp(t, item.Items, "settings", "crop")},
		{"settings.look", schemaProp(t, item.Items, "settings", "look")},
	} {
		if byteArraySchema(field.s) {
			t.Fatalf("%s is an unknown byte schema", field.name)
		}
	}
	if !schemaHasType(picture, "object") || picture.Properties["preset"] == nil {
		t.Fatalf("settings.picture: type=%q types=%v", picture.Type, picture.Types)
	}
	if !schemaHasType(look, "object") || look.Properties["brightness"] == nil {
		t.Fatalf("segment.look: type=%q types=%v", look.Type, look.Types)
	}
	if overlayX.Type != "number" {
		t.Fatalf("overlay.x type %q", overlayX.Type)
	}
	if speed.Type != "number" {
		t.Fatalf("segment.speed type %q", speed.Type)
	}
	if outUS.Type != "integer" || inUS.Type != "integer" {
		t.Fatalf("transition lengths out=%q in=%q", outUS.Type, inUS.Type)
	}
	kinds := enumStrings(kind)
	for _, name := range stitch.TransitionKinds() {
		if !containsString(kinds, name) {
			t.Fatalf("transition.kind enum %v missing %s", kinds, name)
		}
	}
	presets := enumStrings(preset)
	for _, name := range picturePresetEnum() {
		if !containsString(presets, name) {
			t.Fatalf("picture preset enum %v missing %q", presets, name)
		}
	}
	described := stitchApplyDescription() + stitchInspectDescription + stitchCandidateDescription()
	for _, name := range stitch.PictureLookPresets() {
		if !strings.Contains(described, name) {
			t.Fatalf("PictureLookPresets %q missing from schema or tool text", name)
		}
	}
	for _, name := range stitch.TransitionKinds() {
		if !strings.Contains(described, name) && !containsString(kinds, name) {
			t.Fatalf("TransitionKinds %q missing", name)
		}
	}
	if !strings.Contains(stitchInspectDescription, "Store.Enable initializes a legacy project") {
		t.Fatal("inspect description dropped the legacy import sentence")
	}
	if !strings.Contains(described, "snap_silence") {
		t.Fatal("stitch_apply description dropped snap_silence")
	}
	opType := schemaProp(t, item.Items, "type")
	for _, name := range []string{"add_track", "remove_track", "set_track", "add_track_clip", "update_track_clip", "remove_track_clip", "set_automation", "set_eq", "normalize_track", "set_audio_markers", "snap_to_marker"} {
		if !containsString(enumStrings(opType), name) {
			t.Fatalf("operation type enum missing %s: %v", name, enumStrings(opType))
		}
	}
	if gain := schemaProp(t, item.Items, "eq", "gain_db"); !strings.Contains(gain.Description, "0") {
		t.Fatalf("eq.gain_db description: %s", gain.Description)
	}
	points := schemaProp(t, item.Items, "points")
	if points.Items == nil {
		t.Fatal("points items missing")
	}
	if times := schemaProp(t, points.Items, "time_us"); !strings.Contains(times.Description, "project") {
		t.Fatalf("points.time_us description: %s", times.Description)
	}
	if label := schemaProp(t, item.Items, "label"); !strings.Contains(label.Description, "lane") {
		t.Fatalf("label description: %s", label.Description)
	}
	if speech := schemaProp(t, item.Items, "segment", "gain_db"); !strings.Contains(speech.Description, "unity") {
		t.Fatalf("segment.gain_db description: %s", speech.Description)
	}
	pendingOperationPointers(t, item.Items)
}

func TestStitchEditorToolDescriptions(t *testing.T) {
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	registerStitchEditorTools(srv, nil)
	a, b := mcpsdk.NewInMemoryTransports()
	ss, err := srv.Connect(context.Background(), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "fixture", Version: "test"}, nil)
	cs, err := client.Connect(context.Background(), b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	listed, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	inspect := findTool(t, listed.Tools, "stitch_inspect")
	findTool(t, listed.Tools, "stitch_effect_catalog")
	catalog, err := cs.CallTool(context.Background(), &mcpsdk.CallToolParams{Name: "stitch_effect_catalog", Arguments: map[string]any{}})
	if err != nil || catalog.IsError {
		t.Fatalf("effect catalog: %v %v", catalog, err)
	}
	body, err := json.Marshal(catalog.Content)
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range append(stitch.EffectKinds(), "add_reaction_inset", "length_frames", "set_cut_transition") {
		if !strings.Contains(string(body), kind) {
			t.Fatalf("catalog missing %s", kind)
		}
	}
	if !strings.Contains(inspect.Description, "Store.Enable initializes a legacy project") {
		t.Fatalf("inspect description: %s", inspect.Description)
	}
	apply := findTool(t, listed.Tools, "stitch_apply")
	if !strings.Contains(apply.Description, "snap_silence") || !strings.Contains(apply.Description, "microseconds") || !strings.Contains(apply.Description, "canvas pixels") || !strings.Contains(apply.Description, "grayscale") || !strings.Contains(apply.Description, `"kind":"fade"`) {
		t.Fatalf("apply description: %s", apply.Description)
	}
	for _, part := range []string{"eq.gain_db", "segment.gain_db", "fork_stitch_project", "stitch_audio_preview", "2000"} {
		if !strings.Contains(apply.Description, part) {
			t.Fatalf("apply description missing %s", part)
		}
	}
	candidate := findTool(t, listed.Tools, "stitch_candidate_preview")
	for _, part := range []string{"Store.ReadSnapshot", "stitch_edits", "stitch_jobs", "exports", "microseconds", "canvas pixels", "4000000", "grayscale", "fade", "mcp:write"} {
		if !strings.Contains(candidate.Description, part) {
			t.Fatalf("candidate description missing %q: %s", part, candidate.Description)
		}
	}
	candidateSchema := stitchCandidateInputSchema()
	duration := candidateSchema.Properties["duration_us"]
	if duration == nil || duration.Minimum == nil || *duration.Minimum != 1 || duration.Maximum == nil || *duration.Maximum != 4_000_000 {
		t.Fatalf("duration_us schema: %#v", duration)
	}
	if _, err := candidateSchema.Resolve(nil); err != nil {
		t.Fatal(err)
	}
}

func TestEditorSchemasAcceptPartialSettings(t *testing.T) {
	for _, schema := range []*jsonschema.Schema{stitchApplyInputSchema(), stitchCandidateInputSchema()} {
		operations, err := schema.Properties["operations"].Items.Resolve(nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, patch := range []map[string]any{
			{"quality": "preview"},
			{"audio_gain": 0.0, "caption_font": ""},
			{"picture": map[string]any{"brightness": 0.0}, "censor": map[string]any{"enabled": false}, "master": map[string]any{"true_peak_db": 0.0}},
			{"picture": nil, "censor": nil, "master": nil},
		} {
			if err := operations.Validate(map[string]any{"type": "set_settings", "settings": patch}); err != nil {
				t.Errorf("settings patch %v: %v", patch, err)
			}
		}
		if err := operations.Validate(map[string]any{"type": "set_settings", "settings": map[string]any{"quality": 7}}); err == nil {
			t.Fatal("accepted a numeric export quality")
		}
	}
}

func TestMergeSetSettingsKeepsAbsentFields(t *testing.T) {
	var args stitchApplyArgs
	raw := []byte(`{"operations":[{"type":"set_title","title":"Keep"},{"type":"set_settings","settings":{"audio_gain":0,"caption_font":"","picture":{"preset":"grayscale","brightness":0},"censor":{"extra":"dance","enabled":false}}}]}`)
	if err := json.Unmarshal(raw, &args); err != nil {
		t.Fatal(err)
	}
	contrast := 1.2
	current := stitch.Settings{
		Quality: "max", Format: "webm", Background: "#000000", AudioGain: 4,
		CaptionMode: "burn", CaptionFont: "Tomorrow",
		Picture: &stitch.PictureLook{Preset: "punch", Brightness: 0.4, Contrast: &contrast},
		Censor:  &censor.Options{Enabled: true, Mode: "tone", Mask: "bleep", Extra: "keep", PadMS: 20, ToneHz: 900},
	}
	ops, err := mergeSetSettings(current, args.Operations, args.settingsRaw)
	if err != nil {
		t.Fatal(err)
	}
	if ops[0].Type != "set_title" || ops[0].Settings != nil {
		t.Fatalf("title op changed: %+v", ops[0])
	}
	got := ops[1].Settings
	if got == nil || got.Quality != "max" || got.Format != "webm" || got.CaptionMode != "burn" || got.AudioGain != 0 || got.CaptionFont != "" {
		t.Fatalf("scalars: %+v", got)
	}
	if got.Picture == nil || got.Picture.Preset != "grayscale" || got.Picture.Brightness != 0 || got.Picture.Contrast == nil || *got.Picture.Contrast != 1.2 {
		t.Fatalf("picture: %+v", got.Picture)
	}
	if got.Censor == nil || got.Censor.Enabled || got.Censor.Extra != "dance" || got.Censor.Mode != "tone" || got.Censor.ToneHz != 900 || got.Censor.PadMS != 20 {
		t.Fatalf("censor: %+v", got.Censor)
	}
	render := stitch.Settings{Format: "mp4", Quality: "preview", CaptionMode: "none"}
	folded, err := mergeSetSettings(current, []stitch.Operation{
		{Type: "set_render_settings", Settings: &render},
		{Type: "set_settings"},
	}, []json.RawMessage{nil, []byte(`{"audio_gain":0}`)})
	if err != nil {
		t.Fatal(err)
	}
	if folded[1].Settings == nil || folded[1].Settings.Format != "mp4" || folded[1].Settings.Quality != "preview" || folded[1].Settings.CaptionMode != "none" || folded[1].Settings.AudioGain != 0 || folded[1].Settings.CaptionFont != "Tomorrow" {
		t.Fatalf("folded render settings: %+v", folded[1].Settings)
	}
}

func TestValidateCandidatePreview(t *testing.T) {
	rev := int64(3)
	ops := []stitch.Operation{{Type: "set_title", Title: "t"}}
	frame := int64(0)
	duration := int64(1_000)
	base := func() stitchCandidateArgs {
		return stitchCandidateArgs{ProjectID: "00000000-0000-0000-0000-000000000001", ExpectedRevision: &rev, Operations: ops}
	}
	neither := base()
	if err := validateCandidatePreview(&neither); err == nil {
		t.Fatal("accepted neither frame nor duration")
	}
	both := base()
	both.FrameUS, both.DurationUS = &frame, &duration
	if err := validateCandidatePreview(&both); err == nil || !strings.Contains(err.Error(), "not both") {
		t.Fatalf("both: %v", err)
	}
	zero := base()
	zeroDuration := int64(0)
	zero.DurationUS = &zeroDuration
	if err := validateCandidatePreview(&zero); err == nil || !strings.Contains(err.Error(), "4000000") {
		t.Fatalf("zero duration: %v", err)
	}
	tooLong := base()
	long := int64(4_000_001)
	tooLong.DurationUS = &long
	if err := validateCandidatePreview(&tooLong); err == nil {
		t.Fatal("accepted duration above 4000000")
	}
	missingRev := base()
	missingRev.ExpectedRevision = nil
	missingRev.FrameUS = &frame
	if err := validateCandidatePreview(&missingRev); err == nil || !strings.Contains(err.Error(), "expected_revision") {
		t.Fatalf("missing revision: %v", err)
	}
	negative := base()
	badFrame := int64(-1)
	negative.FrameUS = &badFrame
	if err := validateCandidatePreview(&negative); err == nil {
		t.Fatal("accepted a negative frame")
	}
	ok := base()
	ok.DurationUS = &duration
	if err := validateCandidatePreview(&ok); err != nil {
		t.Fatal(err)
	}
	if _, _, err := stitchCandidatePreview(nil)(context.Background(), nil, &ok); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("candidate without a token: %v", err)
	}
	read := withToken(context.Background(), &db.APIToken{UserID: pgtype.UUID{Valid: true}, Scopes: []string{"mcp:read"}})
	if _, _, err := stitchCandidatePreview(nil)(read, nil, &ok); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("candidate with read scope: %v", err)
	}
	write := withToken(context.Background(), &db.APIToken{UserID: pgtype.UUID{Bytes: [16]byte{1}, Valid: true}, Scopes: []string{"mcp:write"}})
	if _, _, err := stitchCandidatePreview(nil)(write, nil, &zero); err == nil || !strings.Contains(err.Error(), "4000000") {
		t.Fatalf("write token reached the database: %v", err)
	}
}

func schemaProp(t *testing.T, s *jsonschema.Schema, path ...string) *jsonschema.Schema {
	t.Helper()
	cur := s
	for _, name := range path {
		if cur == nil || cur.Properties == nil || cur.Properties[name] == nil {
			t.Fatalf("missing schema %s", strings.Join(path, "."))
		}
		cur = cur.Properties[name]
	}
	return cur
}

func schemaHasType(s *jsonschema.Schema, want string) bool {
	if s == nil {
		return false
	}
	if s.Type == want {
		return true
	}
	for _, typ := range s.Types {
		if typ == want {
			return true
		}
	}
	return false
}

func byteArraySchema(s *jsonschema.Schema) bool {
	return s != nil && s.Items != nil && s.Items.Type == "integer" && s.Items.Maximum != nil && *s.Items.Maximum == 255
}

func enumStrings(s *jsonschema.Schema) []string {
	if s == nil {
		return nil
	}
	out := make([]string, 0, len(s.Enum))
	for _, value := range s.Enum {
		out = append(out, strings.TrimSpace(strings.Trim(stringJSON(value), `"`)))
	}
	return out
}

func stringJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

func pendingOperationPointers(t *testing.T, item *jsonschema.Schema) {
	t.Helper()
	typ := reflect.TypeOf(stitch.Operation{})
	for _, name := range []string{"Transition", "Look", "ClearLook", "ClearTransition", "Speed", "SourceInUS", "DurationUS", "SegmentStartUS"} {
		field, ok := typ.FieldByName(name)
		if !ok || field.Type.Kind() != reflect.Pointer {
			t.Logf("pending operation pointer %s", name)
			continue
		}
		jsonName := field.Tag.Get("json")
		jsonName, _, _ = strings.Cut(jsonName, ",")
		if jsonName == "" || item.Properties[jsonName] == nil {
			t.Fatalf("operation pointer %s missing from schema", name)
		}
	}
}
