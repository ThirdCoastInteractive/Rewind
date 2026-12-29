package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestTeaserCaptionToolIsRegistered(t *testing.T) {
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	registerTeaserCaptionTools(srv, nil)
	a, b := mcpsdk.NewInMemoryTransports()
	ss, err := srv.Connect(context.Background(), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test", Version: "test"}, nil)
	cs, err := client.Connect(context.Background(), b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{
		"list_fonts":            true,
		"list_caption_presets":  true,
		"save_caption_preset":   true,
		"delete_caption_preset": true,
		"style_teaser_captions": true,
		"get_stitch_captions":   true,
		"update_stitch_caption": true,
	}
	for _, tool := range tools.Tools {
		if tool.Name == "style_teaser_captions" {
			schema, _ := json.Marshal(tool.InputSchema)
			for _, field := range []string{"font", "font_size", "bold", "outline_width", "outline_color", "chunk_words", "max_lines", "max_chars_per_line", "shadow", "outline_layers", "letter_spacing", "line_height", "animation", "highlight_mode", "highlight_bg", "uppercase", "show_creator_id"} {
				if !strings.Contains(string(schema), `"`+field+`"`) {
					t.Errorf("style override missing from schema: %s", field)
				}
			}
		}
		delete(want, tool.Name)
	}
	for name := range want {
		t.Errorf("missing caption tool %s", name)
	}
}

func TestListFontsReturnsBundledFamiliesAndWeights(t *testing.T) {
	result, _, err := listCaptionFonts()(context.Background(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Content) == 0 {
		t.Fatal("no font inventory content")
	}
	var body struct {
		Fonts []struct {
			Family  string `json:"family"`
			Weights []int  `json:"weights"`
			Source  string `json:"source"`
		} `json:"fonts"`
	}
	if err := json.Unmarshal([]byte(result.Content[0].(*mcpsdk.TextContent).Text), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Fonts) < 6 {
		t.Fatalf("expected at least six available families, got %d", len(body.Fonts))
	}
	for _, want := range []string{"Anton", "Bebas Neue", "Oswald", "Montserrat"} {
		found := false
		for _, f := range body.Fonts {
			if f.Family == want && len(f.Weights) > 0 && f.Source == "bundled" {
				found = true
			}
		}
		if !found {
			t.Errorf("missing bundled font metadata for %s", want)
		}
	}
}

func TestStyleTeaserCaptionsDefaultWrapFitsCanvas(t *testing.T) {
	d := stitch.Document{Version: stitch.CurrentVersion, FPS: 30, Width: 1080, Height: 1920, Segments: []stitch.Segment{{ID: "a", Type: "clip", StartUS: 0, DurationUS: 10_000_000}}}
	d.Captions = []stitch.Caption{{ID: "cap", SegmentID: "a", Text: strings.Repeat("a", 120), StartUS: 1_000_000, EndUS: 2_000_000, Alignment: "unaligned"}}
	styled, err := stitch.StyleTeaserCaptions(d, stitch.TeaserCaptionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	c := styled.Captions[0]
	if c.Style.FontSize != 64 {
		t.Fatalf("font size %v, want 64", c.Style.FontSize)
	}
	budget := stitch.TeaserCaptionRuneBudget(d.Width, c.Style.FontSize, styled.Margins.Left, styled.Margins.Right)
	if budget != 23 || styled.Margins.Left != 0.08 || styled.Margins.Right != 0.08 {
		t.Fatalf("budget %d margins %+v, want 23 runes and 0.08 sides", budget, styled.Margins)
	}
	if stitch.CaptionLineOverflows(d.Width, d.Height, c.Style, c.Text) {
		t.Fatalf("default wrap overflows: %q", c.Text)
	}
	fitted := shrinkTeaserCaptionFont(d.Width, d.Height, c)
	if fitted.Style.FontSize != 64 {
		t.Fatalf("default wrap was shrunk to %v", fitted.Style.FontSize)
	}
}

func TestShrinkTeaserCaptionFontStopsOverflow(t *testing.T) {
	wide := stitch.Caption{ID: "wide", Text: strings.Repeat("a", 50), Style: stitch.CaptionStyle{FontSize: 64, X: 540, Y: 960}}
	fitted := shrinkTeaserCaptionFont(1080, 1920, wide)
	if fitted.Style.FontSize < teaserCaptionFontFloor || fitted.Style.FontSize >= 64 {
		t.Fatalf("size %v", fitted.Style.FontSize)
	}
	if stitch.CaptionLineOverflows(1080, 1920, fitted.Style, fitted.Text) {
		t.Fatal("shrunk caption still overflows")
	}
	floor := shrinkTeaserCaptionFont(1080, 1920, stitch.Caption{ID: "floor", Text: strings.Repeat("a", 80), Style: stitch.CaptionStyle{FontSize: 64, X: 540, Y: 960}})
	if floor.Style.FontSize != teaserCaptionFontFloor {
		t.Fatalf("floor %v", floor.Style.FontSize)
	}
	doc := stitch.Document{Width: 1080, Height: 1920, Captions: []stitch.Caption{wide, {ID: "ok", Text: "hi", Style: stitch.CaptionStyle{FontSize: 64, X: 540, Y: 960}}}}
	ops := teaserCaptionFontFitOps(doc, []string{"wide", "ok"})
	if len(ops) != 1 || ops[0].Caption == nil || ops[0].Caption.ID != "wide" || ops[0].Type != "upsert_caption" {
		t.Fatalf("ops: %#v", ops)
	}
	if len(teaserCaptionFontFitOps(doc, []string{"ok"})) != 0 {
		t.Fatal("fitting caption was shrunk")
	}
}

const captionToolProject = "11111111-1111-4111-8111-111111111111"

func captionToolDoc() stitch.Document {
	return stitch.Document{
		Version: stitch.CurrentVersion, FPS: 30, Width: 1080, Height: 1920,
		Segments: []stitch.Segment{{
			ID: "a", Type: "clip", StartUS: 0, DurationUS: 10_000_000,
			Layout: &stitch.TeaserLayout{Mode: stitch.TeaserLayoutTwoSpeakers, Crops: []stitch.TeaserCrop{
				{Width: 1, Height: .5},
				{Y: .5, Width: 1, Height: .5},
			}},
		}},
		Captions: []stitch.Caption{{
			ID: "cap", SegmentID: "a", Text: "hello", StartUS: 1_000_000, EndUS: 2_000_000,
			Style: stitch.CaptionStyle{Font: "Tomorrow", Bold: true, X: 540, Y: 1728},
		}},
	}
}

func captionWriteContext() context.Context {
	return withToken(context.Background(), &db.APIToken{
		UserID: pgtype.UUID{Bytes: uuid.New(), Valid: true},
		Scopes: []string{"mcp:read", "mcp:write"},
	})
}

type captionProjectFake struct {
	snap         stitch.Snapshot
	getErr       error
	commits      int
	lastKey      string
	lastRevision int64
	opTypes      []string
}

func (f *captionProjectFake) Get(context.Context, pgtype.UUID, pgtype.UUID) (stitch.Snapshot, error) {
	if f.getErr != nil {
		return stitch.Snapshot{}, f.getErr
	}
	return f.snap, nil
}

func (f *captionProjectFake) Commit(_ context.Context, _, _ pgtype.UUID, expectedRevision int64, key string, _ stitch.Actor, _ string, ops []stitch.Operation) (stitch.Result, error) {
	f.commits++
	f.lastKey = key
	f.lastRevision = expectedRevision
	f.opTypes = nil
	for _, op := range ops {
		f.opTypes = append(f.opTypes, op.Type)
	}
	next, _, err := stitch.Apply(f.snap.Document, ops)
	if err != nil {
		return stitch.Result{}, err
	}
	f.snap.Document = next
	f.snap.Revision++
	return stitch.Result{Snapshot: f.snap}, nil
}

func TestGetStitchCaptionsUnknownProject(t *testing.T) {
	f := &captionProjectFake{getErr: stitch.ErrNotFound}
	_, _, err := getStitchCaptions(f)(captionWriteContext(), nil, &getStitchCaptionsArgs{ProjectID: captionToolProject})
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("err=%v", err)
	}
}

func TestGetStitchCaptionsReturnsPlacement(t *testing.T) {
	f := &captionProjectFake{snap: stitch.Snapshot{Revision: 3, Document: captionToolDoc()}}
	res, _, err := getStitchCaptions(f)(captionWriteContext(), nil, &getStitchCaptionsArgs{ProjectID: captionToolProject})
	if err != nil {
		t.Fatal(err)
	}
	body := captionToolBody(t, res)
	caps := body["captions"].([]any)
	c0 := caps[0].(map[string]any)
	for _, key := range []string{"id", "text", "start", "end", "x", "y", "style"} {
		if _, ok := c0[key]; !ok {
			t.Fatalf("missing %s in %#v", key, c0)
		}
	}
	if c0["id"] != "cap" || c0["y"].(float64) != 1728 || f.commits != 0 {
		t.Fatalf("body=%v commits=%d", body, f.commits)
	}
}

func TestUpdateStitchCaptionDryRunWritesNothing(t *testing.T) {
	f := &captionProjectFake{snap: stitch.Snapshot{Revision: 4, Document: captionToolDoc()}}
	res, _, err := updateStitchCaption(f)(captionWriteContext(), nil, &updateStitchCaptionArgs{
		ProjectID: captionToolProject, CaptionID: "cap", Position: "seam", DryRun: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if f.commits != 0 {
		t.Fatal("dry_run wrote")
	}
	if f.snap.Document.Captions[0].Style.Y != 1728 || f.snap.Revision != 4 {
		t.Fatalf("dry_run mutated the project: rev=%d y=%v", f.snap.Revision, f.snap.Document.Captions[0].Style.Y)
	}
	body := captionToolBody(t, res)
	if body["dry_run"] != true {
		t.Fatalf("body=%v", body)
	}
	c0 := body["captions"].([]any)[0].(map[string]any)
	if c0["x"].(float64) != 540 || c0["y"].(float64) != 960 || c0["text"] != "hello" {
		t.Fatalf("would-write caption: %#v", c0)
	}
}

func TestUpdateStitchCaptionUnknownCaption(t *testing.T) {
	f := &captionProjectFake{snap: stitch.Snapshot{Revision: 4, Document: captionToolDoc()}}
	_, _, err := updateStitchCaption(f)(captionWriteContext(), nil, &updateStitchCaptionArgs{
		ProjectID: captionToolProject, CaptionID: "missing", Position: "seam",
	})
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("err=%v", err)
	}
	if f.commits != 0 {
		t.Fatal("unknown caption wrote")
	}
}

func TestUpdateStitchCaptionMintsOperationKey(t *testing.T) {
	f := &captionProjectFake{snap: stitch.Snapshot{Revision: 4, Document: captionToolDoc()}}
	text := "fixed"
	_, _, err := updateStitchCaption(f)(captionWriteContext(), nil, &updateStitchCaptionArgs{
		ProjectID: captionToolProject, CaptionID: "cap", Text: &text, OperationKey: "move-seam",
	})
	if err != nil {
		t.Fatal(err)
	}
	if f.commits != 1 || f.lastKey != "move-seam" || len(f.opTypes) != 1 || f.opTypes[0] != "upsert_caption" {
		t.Fatalf("commit key=%q ops=%v commits=%d", f.lastKey, f.opTypes, f.commits)
	}
	if f.snap.Document.Captions[0].Text != "fixed" {
		t.Fatalf("stored text %q", f.snap.Document.Captions[0].Text)
	}
	f.commits = 0
	f.lastKey = ""
	_, _, err = updateStitchCaption(f)(captionWriteContext(), nil, &updateStitchCaptionArgs{
		ProjectID: captionToolProject, CaptionID: "cap", Position: "lower_third",
	})
	if err != nil {
		t.Fatal(err)
	}
	if f.commits != 1 || f.lastKey == "" || f.lastKey == "move-seam" {
		t.Fatalf("minted key %q commits=%d", f.lastKey, f.commits)
	}
}

func captionToolBody(t *testing.T, res *mcpsdk.CallToolResult) map[string]any {
	t.Helper()
	if res == nil || len(res.Content) == 0 {
		t.Fatal("empty tool result")
	}
	text, ok := res.Content[0].(*mcpsdk.TextContent)
	if !ok {
		t.Fatalf("content %T", res.Content[0])
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(text.Text), &body); err != nil {
		t.Fatal(err)
	}
	return body
}
