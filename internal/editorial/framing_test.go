package editorial

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/stitch"
)

func TestMovingSpeakerObservation(t *testing.T) {
	narrow := stitch.TeaserCrop{X: .4, Width: .3, Height: 1}
	wide := stitch.TeaserCrop{X: .2, Width: .6, Height: 1}
	d := stitch.Document{Version: stitch.CurrentVersion, Width: 1080, Height: 1920, FPS: 30, Segments: []stitch.Segment{{Type: "video", ID: "host", VideoID: "6ef0bd76-310c-4509-8885-c5ebdb360d52", SourceInUS: 15e6, DurationUS: 8e6, Layout: &stitch.TeaserLayout{Mode: "single_speaker", Fit: "contain", Crops: []stitch.TeaserCrop{narrow}, Keyframes: []stitch.TeaserKeyframe{{At: 4, Crops: []stitch.TeaserCrop{wide}}}}}}}
	dims := func(string) (stitch.SourceDimensions, error) {
		return stitch.SourceDimensions{Width: 1920, Height: 1080}, nil
	}
	tl, e := stitch.ProjectTimeline(d, nil)
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		time           int64
		x              float64
		classification string
		span           int64
	}{{1e6, .5, "inside", 0}, {2e6, .35, "clipped", 0}, {3e6, .28, "outside", 0}, {4e6, .28, "inside", 4e6}, {5e6, .14, "clipped", 4e6}} {
		box := observedBox{X: tc.x, Y: .2, Width: .1, Height: .35, Time: &tc.time}
		m, e := measureSubject(tl, box, 0, 8e6, dims)
		if e != nil || m["classification"] != tc.classification || m["span_start_us"] != tc.span || m["source_time_us"] != tc.time+15e6 {
			t.Fatalf("at %d: %+v %v", tc.time, m, e)
		}
	}
	d.Segments[0].Layout.Fit = "cover"
	tl, e = stitch.ProjectTimeline(d, nil)
	if e != nil {
		t.Fatal(e)
	}
	box := observedBox{X: .28, Y: .2, Width: .1, Height: .35}
	m, e := measureSubject(tl, box, 4e6, 8e6, dims)
	if e != nil || m["classification"] != "clipped" {
		t.Fatalf("cover crop not applied: %+v %v", m, e)
	}
	box.X = -.1
	if _, e = measureSubject(tl, box, 4e6, 8e6, dims); e == nil {
		t.Fatal("accepted an out-of-frame subject")
	}
}

func TestTeaserDefaultsAndMeasurementHistory(t *testing.T) {
	svc, human, video := editorialFixture(t)
	ctx := t.Context()
	result, e := stitch.NewStore(svc.DB).CreateTeaser(ctx, stitch.TeaserCreateInput{
		Owner: human.User, Title: "Moving speaker", OperationKey: "new-portrait", Actor: stitch.Actor{Kind: "user", ID: human.User.String()},
		Segments: []stitch.Segment{{VideoID: video, SourceInUS: 30e6, DurationUS: 120e6, Layout: &stitch.TeaserLayout{Mode: "single_speaker", Fit: "contain", Crops: []stitch.TeaserCrop{{X: .4, Width: .3, Height: 1}}}}},
	})
	if e != nil {
		t.Fatal(e)
	}
	if c := result.Snapshot.Document.Settings.Censor; c == nil || !c.Enabled {
		t.Fatal("required show censor not enabled")
	}
	// A manual reviewer can inspect the uncensored source preview with a
	// timing warning. The very same document must not export in that state.
	tx, e := svc.DB.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	doc := result.Snapshot.Document
	opts := stitch.ResolveRenderOptions(stitch.RenderOptions{Format: "mp4", Quality: "high"}, doc)
	_, buildErr := stitch.BuildRenderSnapshotWithAssets(ctx, tx, human.User, result.Snapshot.ID, doc, opts, "export")
	if e = tx.Rollback(ctx); e != nil {
		t.Fatal(e)
	}
	if buildErr == nil || !strings.Contains(buildErr.Error(), "has no word timings") {
		t.Fatalf("export bypassed source timing requirement: %v", buildErr)
	}
	p := result.Snapshot.ID.String()
	guest := Actor{User: human.User, Identity: "token:editor", Write: true}
	input := Input{Project: p, Revision: 1, Key: "measure", Reason: "Host leans left", Options: M{"category": "framing", "status": "reviewed", "start_us": 5e6, "end_us": 6e6, "subject_box": M{"x": .35, "y": .2, "width": .1, "height": .4}}}
	out, e := svc.Run(ctx, guest, "record_validation_evidence", input)
	if e != nil || out["status"] != "concern" || !bytes.Contains(data(out), []byte(`"classification":"clipped"`)) {
		t.Fatalf("%+v %v", out, e)
	}
	report, e := svc.Run(ctx, human, "validate_stitch_project", Input{Project: p, Revision: 1})
	if e != nil || !bytes.Contains(data(report), []byte(`"classification":"clipped"`)) || bytes.Contains(data(report), []byte("Required censoring disabled")) {
		t.Fatalf("%s %v", data(report), e)
	}
	input.Options["status"] = "confirmed"
	input.Key = "confirm"
	if _, e = svc.Run(ctx, guest, "record_validation_evidence", input); !errors.Is(e, Denied) {
		t.Fatalf("non-human confirmation: %v", e)
	}
	if _, e = svc.Run(ctx, human, "record_validation_evidence", input); e != nil {
		t.Fatal(e)
	}
	report, e = svc.Run(ctx, human, "validate_stitch_project", Input{Project: p, Revision: 1})
	if e != nil || !bytes.Contains(data(report), []byte("Repair the crop")) {
		t.Fatalf("%s %v", data(report), e)
	}
}
