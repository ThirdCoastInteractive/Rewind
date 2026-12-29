package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestStitchRenderToolSchemasAndTeaserCalls(t *testing.T) {
	ctx := context.Background()
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "fixture", Version: "1"}, nil)
	registerStitchEditorRenderTools(srv, nil)
	a, b := mcpsdk.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "fixture", Version: "1"}, nil)
	cs, err := client.Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	listed, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	required := map[string][]string{
		"stitch_preview":        {"project_id", "revision", "start_us", "end_us"},
		"stitch_frame":          {"project_id", "revision", "operation_key", "frame_time_us"},
		"preview_caption_frame": {"project_id", "revision", "time_us"},
	}
	schemas := map[string]map[string]any{}
	for _, tool := range listed.Tools {
		if _, ok := required[tool.Name]; !ok {
			continue
		}
		data, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		var schema map[string]any
		if err := json.Unmarshal(data, &schema); err != nil {
			t.Fatal(err)
		}
		var got []string
		if raw, ok := schema["required"].([]any); ok {
			for _, name := range raw {
				got = append(got, name.(string))
			}
		}
		if !reflect.DeepEqual(got, required[tool.Name]) {
			t.Errorf("%s required = %v, want %v", tool.Name, got, required[tool.Name])
		}
		schemas[tool.Name] = schema
	}
	for name := range required {
		if schemas[name] == nil {
			t.Fatalf("tool %s not listed", name)
		}
	}
	if desc := findTool(t, listed.Tools, "stitch_preview").Description; !containsAll(desc, "4 seconds", "low resolution", "No render job or output file", "saved censor setting", "legacy project") {
		t.Errorf("preview description omits direct bounds/censor behavior: %s", desc)
	}
	for _, name := range []string{"stitch_export", "stitch_export_batch", "batch_export"} {
		tool := findTool(t, listed.Tools, name)
		if !containsAll(tool.Description, "Word timing runs automatically", "censor.enabled=false", "every source show is marked uncensored") {
			t.Errorf("%s description omits timing or upload policy: %s", name, tool.Description)
		}
		raw, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.ToLower(string(raw)), "fallback") {
			t.Errorf("%s schema contains fallback: %s", name, raw)
		}
	}
	for _, name := range []string{"stitch_export"} {
		tool := findTool(t, listed.Tools, name)
		if !strings.Contains(tool.Description, "Lower number renders first") {
			t.Errorf("%s description = %q", name, tool.Description)
		}
		raw, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		var schema map[string]any
		if err := json.Unmarshal(raw, &schema); err != nil {
			t.Fatal(err)
		}
		props, _ := schema["properties"].(map[string]any)
		if pri, ok := props["priority"].(map[string]any); ok {
			desc, _ := pri["description"].(string)
			if !strings.Contains(desc, "Lower number renders first") {
				t.Errorf("%s priority description = %q", name, desc)
			}
		}
		if strings.Contains(strings.ToLower(string(raw)), "fallback") {
			t.Errorf("%s schema contains fallback: %s", name, raw)
		}
	}
	if desc := findTool(t, listed.Tools, "stitch_render_status").Description; !containsAll(desc, "canvas width", "segment layout", "image content", "4.5 MiB", "asset_url", "one hour", "public base URL") {
		t.Errorf("render status description omits inline image budget or signed URL fallback: %s", desc)
	}
	for _, call := range teaserCheckNextCalls("project", 4, 30, true) {
		toolName := call["tool"].(string)
		args := call["arguments"].(map[string]any)
		for _, field := range required[toolName] {
			if _, ok := args[field]; !ok {
				t.Errorf("%s next_call misses required %s: %#v", toolName, field, args)
			}
		}
		if toolName == "stitch_frame" && (args["format"] != "png" || args["scope"] != nil) {
			t.Errorf("frame next_call should request a PNG without scope: %#v", args)
		}
		if toolName == "stitch_preview" && (args["operation_key"] != nil || args["end_us"].(int64) > 4_000_000) {
			t.Errorf("preview call is not a bounded direct render: %#v", args)
		}
	}
}

func TestRenderArgumentDefaultsAndFrameRangeError(t *testing.T) {
	opts := stitch.ResolveRenderOptions(stitch.RenderOptions{Scope: "range"}, stitch.Document{})
	if opts.Format != "mp4" || opts.Quality != "high" || opts.CaptionMode != "burn" || opts.Scope != "range" {
		t.Fatalf("render defaults: %+v", opts)
	}
	start, end, frameTime := int64(0), int64(1_000_000), int64(250_000)
	_, _, err := stitchFrameMCP(nil)(context.Background(), nil, &stitchFrameArgs{StartUS: &start, EndUS: &end, FrameTimeUS: &frameTime})
	if err == nil || !containsAll(err.Error(), "one instant", "stitch_preview") {
		t.Fatalf("frame range error = %v", err)
	}
}

func TestReadyPreviewAssetURLIsSignedAndKindScoped(t *testing.T) {
	t.Setenv("SESSION_SECRET", "preview-url-test-secret")
	id := pgtype.UUID{Bytes: uuid.MustParse("11111111-1111-4111-8111-111111111111"), Valid: true}
	job := stitch.RenderJob{ID: id, Kind: "preview", Status: "ready", AssetURL: "/api/stitch/11111111-1111-4111-8111-111111111111/stream"}
	assetURL := mcpStitchAssetURL(job)
	parsed, err := url.Parse(assetURL)
	if err != nil {
		t.Fatal(err)
	}
	q := parsed.Query()
	if q.Get("exp") == "" || q.Get("sig") == "" || q.Get("kind") != "preview" {
		t.Fatalf("preview asset URL is not scoped/signed: %s", assetURL)
	}
	if !ValidStitchAssetSignature(id.String(), "preview", q.Get("exp"), q.Get("sig"), time.Now()) {
		t.Fatal("preview URL signature did not validate")
	}
	if ValidStitchFrameSignature(id.String(), q.Get("exp"), q.Get("sig"), time.Now()) {
		t.Fatal("preview URL signature authorized a legacy frame")
	}
	job.Kind = "export"
	if got := mcpStitchAssetURL(job); !strings.Contains(got, "sig=") {
		t.Fatalf("export asset URL was not signed: %s", got)
	}
}

func findTool(t *testing.T, tools []*mcpsdk.Tool, name string) *mcpsdk.Tool {
	t.Helper()
	for _, tool := range tools {
		if tool.Name == name {
			return tool
		}
	}
	t.Fatalf("tool %s not found", name)
	return nil
}

func containsAll(s string, parts ...string) bool {
	for _, p := range parts {
		if !strings.Contains(s, p) {
			return false
		}
	}
	return true
}

func TestStitchCensorOptionsLeaveBlankOff(t *testing.T) {
	if got := (*stitchCensorArgs)(nil).options(censor.Options{}); got != nil {
		t.Fatalf("nil options %#v", got)
	}
	blank := applyStitchCensorArg(stitch.RenderOptions{Format: "webm"}, nil)
	if blank.Format != "webm" || blank.Censor != nil {
		t.Fatalf("blank censor %#v", blank)
	}
	on := true
	got := (&stitchCensorArgs{Enabled: &on, Mode: "tone"}).options(censor.Options{})
	if got == nil || !got.Enabled || got.Mode != "tone" {
		t.Fatalf("%#v", got)
	}
}

func TestStitchCensorEnabledKeepsSavedFilter(t *testing.T) {
	on := true
	allow := "shit"
	base := censor.Options{Mode: "tone", Mask: "asterisks", Moderate: true, Allow: allow, PadMS: 60, ToneHz: 1000}
	got := (&stitchCensorArgs{Enabled: &on}).options(base)
	if got == nil || !got.Enabled || !got.Moderate || got.Mode != "tone" || got.Allow != "shit" || got.PadMS != 60 || got.ToneHz != 1000 {
		t.Fatalf("%#v", got)
	}
	empty := ""
	cleared := (&stitchCensorArgs{Enabled: &on, Allow: &empty}).options(base)
	if cleared == nil || cleared.Allow != "" {
		t.Fatalf("explicit empty allow list should allow no terms: %#v", cleared)
	}
}

func TestStitchCensorQueueKeepsPresenceUntilSavedDefaultsAreKnown(t *testing.T) {
	off := false
	zero := float64(0)
	empty := ""
	args := &stitchCensorArgs{Enabled: &off, Moderate: &off, PadMS: &zero, Allow: &empty}
	options := applyStitchCensorArg(stitch.RenderOptions{Format: "mp4"}, args)
	if options.Censor != nil || options.CensorPatch == nil {
		t.Fatalf("queue options eagerly materialized runtime censor defaults: %+v", options)
	}
	resolved := options.CensorPatch.Apply(&censor.Options{Enabled: true, Moderate: true, Mode: "tone", Mask: "bleep", PadMS: 80, ToneHz: 1300, Allow: "saved"})
	if resolved.Enabled || resolved.Moderate || resolved.PadMS != 0 || resolved.Allow != "" || resolved.Mode != "tone" || resolved.Mask != "bleep" || resolved.ToneHz != 1300 {
		t.Fatalf("partial override lost saved defaults or explicit false/zero/empty: %+v", resolved)
	}
}

func TestStitchCensorArgsDecodeExplicitEmptyClearValues(t *testing.T) {
	var args stitchCensorArgs
	if err := json.Unmarshal([]byte(`{"extra":"","clip":""}`), &args); err != nil {
		t.Fatal(err)
	}
	if args.Extra == nil || *args.Extra != "" || args.Clip == nil || *args.Clip != "" {
		t.Fatalf("explicit empty values lost presence: %+v", args)
	}
	base := censor.Options{Enabled: true, Mode: "clip", Extra: "saved terms", Clip: "saved-clip"}
	resolved := args.options(base)
	if resolved == nil || resolved.Extra != "" || resolved.Clip != "" {
		t.Fatalf("explicit empty values did not clear saved settings: %+v", resolved)
	}
}

func TestStitchRenderStatusOmitsMissingCensorColumn(t *testing.T) {
	missing, err := censorResultPayload(nil, &pgconn.PgError{Code: "42703"})
	if err != nil || len(missing) != 0 {
		t.Fatalf("missing column: raw=%s err=%v", missing, err)
	}
	if _, err := censorResultPayload(nil, errors.New("db down")); err == nil {
		t.Fatal("non-column error was ignored")
	}
	if got, err := censorResultPayload([]byte("null"), nil); err != nil || len(got) != 0 {
		t.Fatalf("null payload=%s err=%v", got, err)
	}
	raw, err := censorResultPayload([]byte(`{"hits":1}`), nil)
	if err != nil || string(raw) != `{"hits":1}` {
		t.Fatalf("payload=%s err=%v", raw, err)
	}
	res, _, err := stitchRenderStatusResult(stitch.RenderJob{Kind: "export", Status: "queued"}, stitchFrameRawBudget)
	if err != nil {
		t.Fatal(err)
	}
	if err := attachStitchCensorResult(res, missing); err != nil {
		t.Fatal(err)
	}
	text := res.Content[0].(*mcpsdk.TextContent).Text
	if strings.Contains(text, "censor_result") {
		t.Fatalf("missing column leaked into status: %s", text)
	}
	if err := attachStitchCensorResult(res, raw); err != nil {
		t.Fatal(err)
	}
	text = res.Content[0].(*mcpsdk.TextContent).Text
	if !strings.Contains(text, `"censor_result"`) || !strings.Contains(text, `"hits"`) {
		t.Fatalf("status missing censor_result: %s", text)
	}
}

func TestStitchRenderStatusExposesMeasuredExportLoudness(t *testing.T) {
	lufs := float32(-14.25)
	res, _, err := stitchRenderStatusResult(stitch.RenderJob{Kind: "export", Status: "ready", LoudnessLUFS: &lufs}, stitchFrameRawBudget)
	if err != nil {
		t.Fatal(err)
	}
	text, ok := res.Content[0].(*mcpsdk.TextContent)
	if !ok {
		t.Fatalf("unexpected response content %T", res.Content[0])
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(text.Text), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["loudness_lufs"] != float64(lufs) {
		t.Fatalf("loudness_lufs = %#v", payload["loudness_lufs"])
	}
}
