package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/captions"
)

func TestTeaserToolsOnMCPWire(t *testing.T) {
	srv := newServer(nil)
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
	want := map[string]bool{"get_shortform_workflow": true, "suggest_teasers": true, "create_teaser": true, "set_teaser_layout": true, "suggest_stack_layout": true, "check_teaser": true, "style_teaser_captions": true}
	for _, tool := range listed.Tools {
		delete(want, tool.Name)
	}
	for missing := range want {
		t.Errorf("missing teaser tool %s", missing)
	}
	guide, err := cs.CallTool(context.Background(), &mcpsdk.CallToolParams{Name: "get_shortform_workflow", Arguments: map[string]any{}})
	if err != nil || guide.IsError || len(guide.Content) == 0 {
		t.Fatalf("shortform workflow unavailable: %v", err)
	}
}

func TestTeaserCandidateFromShortUsesNestedBounds(t *testing.T) {
	parentID := mustTestUUID("11111111-1111-1111-1111-111111111111")
	shortID := mustTestUUID("22222222-2222-2222-2222-222222222222")
	videoID := mustTestUUID("33333333-3333-3333-3333-333333333333")
	parent := nestedContextWindow{ListContextWindowsForVideoRow: &db.ListContextWindowsForVideoRow{ID: parentID, VideoID: videoID, Title: "Studio Banter", Kind: "window"}}
	sh := &db.ListContextWindowsForVideoRow{ID: shortID, VideoID: videoID, ParentID: parentID, Title: "Casio punch", Hook: "that's the joke", StartTs: 12, EndTs: 28, Kind: "short"}
	got := teaserCandidateFromShort(parent, sh, nil)
	if got["kind"] != "short" {
		t.Fatalf("kind: %v", got["kind"])
	}
	seg, ok := got["segment"].(planSegmentInput)
	if !ok || seg.Start != 12 || seg.End != 28 || seg.ContextWindowID != shortID.String() {
		t.Fatalf("segment: %+v", got["segment"])
	}
	if got["title"] != "Studio Banter · Casio punch" {
		t.Fatalf("title: %v", got["title"])
	}
	if got["bounds_source"] != "context_window" || got["window_start"] != 12.0 || got["window_end"] != 28.0 {
		t.Fatalf("unaligned bounds: %#v", got)
	}
}

func mustTestUUID(s string) pgtype.UUID {
	var id pgtype.UUID
	if err := id.Scan(s); err != nil {
		panic(err)
	}
	return id
}

func TestTeaserCandidateDropsEmptyBounds(t *testing.T) {
	parent := nestedContextWindow{ListContextWindowsForVideoRow: &db.ListContextWindowsForVideoRow{Title: "Chapter"}}
	empty := &db.ListContextWindowsForVideoRow{Title: "Empty", Hook: "no such line", StartTs: 0, EndTs: 0}
	if got := teaserCandidateFromShort(parent, empty, nil); got != nil {
		t.Fatalf("zero-length candidate returned: %#v", got)
	}
	window := &db.ListContextWindowsForVideoRow{Title: "Beat", Hook: "that's the joke", StartTs: 40, EndTs: 55}
	got := teaserCandidateFromShort(parent, window, []captions.Cue{{Start: 10, End: 9, Text: "that's the joke"}})
	if got == nil || got["bounds_source"] != "context_window" {
		t.Fatalf("failed alignment replaced the window: %#v", got)
	}
	seg := got["segment"].(planSegmentInput)
	if seg.Start != 40 || seg.End != 55 || (seg.Start == 0 && seg.End == 0) {
		t.Fatalf("segment: %+v", seg)
	}
	if !positiveTeaserSpan(0, 5) || positiveTeaserSpan(0, 0) || positiveTeaserSpan(5, 5) {
		t.Fatal("positive span check")
	}
}

func TestCreateTeaserDurationCap(t *testing.T) {
	ctx := withToken(context.Background(), &db.APIToken{UserID: mustTestUUID("44444444-4444-4444-4444-444444444444"), Scopes: []string{"mcp:write"}})
	video := "33333333-3333-3333-3333-333333333333"
	if _, err := teaserCreateSpan(1, 0, 600, 0); err != nil {
		t.Fatalf("600s segment: %v", err)
	}
	if _, err := teaserCreateSpan(1, 0, teaserSegmentMaxSeconds, 0); err != nil {
		t.Fatalf("900s segment: %v", err)
	}
	if _, err := teaserCreateSpan(4, 0, teaserSegmentMaxSeconds, 3*teaserSegmentMaxSeconds); err != nil {
		t.Fatalf("3600s total: %v", err)
	}
	// A duration-valid create reaches the store. A nil store panics only after that check.
	err, reached := callCreateTeaserPastDuration(ctx, &createTeaserArgs{OperationKey: "ok-600", Segments: []teaserRange{{VideoID: video, Start: 0, End: 600}}})
	if err != nil || !reached {
		t.Fatalf("600s segment rejected: err=%v reachedStore=%v", err, reached)
	}
	_, _, err = createTeaser(nil)(ctx, nil, &createTeaserArgs{OperationKey: "over-segment", Segments: []teaserRange{{VideoID: video, Start: 0, End: teaserSegmentMaxSeconds + 1}}})
	if err == nil || !strings.Contains(err.Error(), "limit 900 seconds") {
		t.Fatalf("segment cap: %v", err)
	}
	_, _, err = createTeaser(nil)(ctx, nil, &createTeaserArgs{OperationKey: "over-total", Segments: []teaserRange{
		{VideoID: video, Start: 0, End: 900},
		{VideoID: video, Start: 0, End: 900},
		{VideoID: video, Start: 0, End: 900},
		{VideoID: video, Start: 0, End: 900},
		{VideoID: video, Start: 0, End: 1},
	}})
	if err == nil || !strings.Contains(err.Error(), "at most 3600 seconds") {
		t.Fatalf("total cap: %v", err)
	}
	_, _, err = createTeaser(nil)(ctx, nil, &createTeaserArgs{OperationKey: "allow-segment", AllowLong: true, Segments: []teaserRange{{VideoID: video, Start: 0, End: 901}}})
	if err == nil || !strings.Contains(err.Error(), "limit 900 seconds") {
		t.Fatalf("allow_long does not raise the segment cap: %v", err)
	}
}

func callCreateTeaserPastDuration(ctx context.Context, a *createTeaserArgs) (err error, reachedStore bool) {
	defer func() {
		if recover() != nil {
			reachedStore = true
		}
	}()
	_, _, err = createTeaser(nil)(ctx, nil, a)
	return err, false
}

func TestCheckTeaserDurationAndLolcow(t *testing.T) {
	portrait := func(seconds float64, title string) stitch.Document {
		return stitch.Document{Title: title, Width: 1080, Height: 1920, Segments: []stitch.Segment{{StartUS: 0, DurationUS: int64(seconds * 1e6)}}}
	}
	landscape := stitch.Document{Title: "clip", Width: 1920, Height: 1080, Segments: []stitch.Segment{{StartUS: 0, DurationUS: 200_000_000}}}
	issues := teaserTimingIssues(landscape, nil)
	if len(issues) != 1 || issues[0]["severity"] != "error" || !strings.Contains(issues[0]["message"].(string), "180-second") || strings.Contains(issues[0]["message"].(string), "1800") {
		t.Fatalf("landscape: %#v", issues)
	}
	issues = teaserTimingIssues(portrait(200, "clip"), nil)
	if len(issues) != 0 {
		t.Fatalf("portrait under 1800: %#v", issues)
	}
	issues = teaserTimingIssues(portrait(1801, "clip"), nil)
	if len(issues) != 1 || issues[0]["severity"] != "error" || !strings.Contains(issues[0]["message"].(string), "1800-second") {
		t.Fatalf("portrait over 1800: %#v", issues)
	}
	issues = teaserTimingIssues(portrait(700, "The LolCow tape"), nil)
	if len(issues) != 1 || issues[0]["severity"] != "warning" || issues[0]["message"] != "a lolcow moment is longer than 10 minutes" {
		t.Fatalf("lolcow title: %#v", issues)
	}
	issues = teaserTimingIssues(portrait(601, "episode"), []string{"studio", "LOLCOW"})
	if len(issues) != 1 || issues[0]["severity"] != "warning" {
		t.Fatalf("lolcow tag: %#v", issues)
	}
	issues = teaserTimingIssues(portrait(600, "lolcow"), nil)
	if len(issues) != 0 {
		t.Fatalf("exactly 10 minutes: %#v", issues)
	}
	longLandscape := stitch.Document{Title: "lolcow", Width: 1920, Height: 1080, Segments: []stitch.Segment{{StartUS: 0, DurationUS: 700_000_000}}}
	issues = teaserTimingIssues(longLandscape, nil)
	if len(issues) != 2 || issues[0]["severity"] != "error" || issues[1]["severity"] != "warning" {
		t.Fatalf("landscape lolcow: %#v", issues)
	}
	issues = teaserTimingIssues(stitch.Document{Title: "lolcow", Width: 1080, Height: 1920}, nil)
	if len(issues) != 1 || issues[0]["severity"] != "error" {
		t.Fatalf("empty lolcow: %#v", issues)
	}
}

func TestTeaserPreviewNextCallUsesDirectBoundedRenderer(t *testing.T) {
	calls := teaserCheckNextCalls("81cba114-0a4d-42bf-9e95-abc1b516a6e8", 11, 106.999999, true)
	if len(calls) != 2 || calls[0]["tool"] != "stitch_preview" || calls[1]["tool"] != "stitch_frame" {
		t.Fatalf("next calls: %#v", calls)
	}
	args := calls[0]["arguments"].(map[string]any)
	if args["start_us"] != int64(0) || args["end_us"] != int64(4_000_000) || args["operation_key"] != nil {
		t.Fatalf("preview range: %#v", args)
	}
	if _, _, ok := teaserPreviewSpan(0); ok {
		t.Fatal("zero duration still produced a preview range")
	}
}
func TestTeaserLayoutValidation(t *testing.T) {
	valid := []stitch.TeaserLayout{
		{Mode: "single_speaker", Crops: []stitch.TeaserCrop{{X: 0, Y: 0, Width: 1, Height: 1}}},
		{Mode: "two_speakers", Crops: []stitch.TeaserCrop{{X: 0, Y: 0, Width: .5, Height: 1}, {X: .5, Y: 0, Width: .5, Height: 1}}},
		{Mode: "screen_hosts", Crops: []stitch.TeaserCrop{{X: 0, Y: 0, Width: 1, Height: .6}, {X: 0, Y: .6, Width: .5, Height: .4}, {X: .5, Y: .6, Width: .5, Height: .4}}},
		{Mode: "preserve_scene"},
	}
	for _, layout := range valid {
		if err := validateTeaserLayout(layout); err != nil {
			t.Errorf("valid layout rejected: %+v: %v", layout, err)
		}
	}
	for _, layout := range []stitch.TeaserLayout{
		{Mode: "unknown"},
		{Mode: "single_speaker"},
		{Mode: "screen_hosts", Crops: []stitch.TeaserCrop{{X: 0, Y: 0, Width: 1, Height: .5}, {X: 0, Y: .5, Width: 1, Height: .5}}},
		{Mode: "preserve_scene", Crops: []stitch.TeaserCrop{{X: 0, Y: 0, Width: 1, Height: 1}, {X: 0, Y: 0, Width: 1, Height: 1}}},
		{Mode: "single_speaker", Crops: []stitch.TeaserCrop{{X: .9, Y: 0, Width: .2, Height: 1}}},
	} {
		if err := validateTeaserLayout(layout); err == nil {
			t.Errorf("invalid layout accepted: %+v", layout)
		}
	}
}

func TestTeaserParentWhenOmitted(t *testing.T) {
	src := "55555555-5555-4555-8555-555555555555"
	other := "66666666-6666-4666-8666-666666666666"
	video := "33333333-3333-3333-3333-333333333333"
	parent, explicit, err := teaserParentProject(&createTeaserArgs{}, []teaserRange{{VideoID: video}})
	if err != nil || explicit || parent != nil {
		t.Fatalf("no source: parent=%v explicit=%v err=%v", parent, explicit, err)
	}
	parent, explicit, err = teaserParentProject(&createTeaserArgs{}, []teaserRange{{VideoID: video, SourceProjectID: src}})
	if err != nil || explicit || parent == nil || uuidString(*parent) != src {
		t.Fatalf("segment source: parent=%v explicit=%v err=%v", parent, explicit, err)
	}
	parent, explicit, err = teaserParentProject(&createTeaserArgs{SourceProjectID: src}, []teaserRange{{VideoID: video, SourceProjectID: other}})
	if err != nil || explicit || parent == nil || uuidString(*parent) != src {
		t.Fatalf("request source: parent=%v explicit=%v err=%v", parent, explicit, err)
	}
	parent, explicit, err = teaserParentProject(&createTeaserArgs{ParentProjectID: other}, []teaserRange{{VideoID: video, SourceProjectID: src}})
	if err != nil || !explicit || parent == nil || uuidString(*parent) != other {
		t.Fatalf("caller parent: parent=%v explicit=%v err=%v", parent, explicit, err)
	}
	parent, explicit, err = teaserParentProject(&createTeaserArgs{}, []teaserRange{{SourceProjectID: src}, {ParentProjectID: other}})
	if err != nil || explicit || parent != nil {
		t.Fatalf("disagreeing segments: parent=%v explicit=%v err=%v", parent, explicit, err)
	}
	parent, explicit, err = teaserParentProject(&createTeaserArgs{}, []teaserRange{{ParentProjectID: src}, {SourceProjectID: src}})
	if err != nil || explicit || parent == nil || uuidString(*parent) != src {
		t.Fatalf("segment parent field: parent=%v explicit=%v err=%v", parent, explicit, err)
	}
	if _, _, err = teaserParentProject(&createTeaserArgs{ParentProjectID: "nope"}, nil); err == nil || !strings.Contains(err.Error(), "parent_project_id") {
		t.Fatalf("invalid parent: %v", err)
	}
	ctx := withToken(context.Background(), &db.APIToken{UserID: mustTestUUID("44444444-4444-4444-4444-444444444444"), Scopes: []string{"mcp:write"}})
	_, _, err = createTeaser(nil)(ctx, nil, &createTeaserArgs{OperationKey: "bad-parent", ParentProjectID: "nope", Segments: []teaserRange{{VideoID: video, Start: 0, End: 10}}})
	if err == nil || !strings.Contains(err.Error(), "parent_project_id") {
		t.Fatalf("invalid parent reached the store: %v", err)
	}
}
