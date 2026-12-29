package stitch

import (
	"reflect"
	"testing"

	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

func TestEndCardBoundary(t *testing.T) {
	const boundary int64 = 28510 * 1000000 / 30
	d := Document{Version: 1, Title: "Hate Watch fixture", Width: 1920, Height: 1080, FPS: 30,
		Segments: []Segment{{ID: "open", Type: "video", VideoID: "a", DurationUS: 12000000}, {ID: "content", Type: "video", VideoID: "b", StartUS: 12000000, DurationUS: boundary - 12000000 + 4}, {ID: "old", Type: "video", VideoID: "old", StartUS: boundary + 4, DurationUS: 21000000, Branding: &BrandingRef{Role: "end_card"}}},
		Captions: []Caption{{ID: "caption", SegmentID: "open", Text: "Hello", StartUS: 10000, EndUS: 1500000}},
		Tracks:   []Track{{ID: "track", Kind: TrackAudio, Name: "Music", Clips: []TrackClip{{ID: "intro", VideoID: "c", DurationUS: 5000000}}}},
		Overlays: []Overlay{{ID: "lower", Kind: "text", Text: "Hello", EndUS: 5000000, Opacity: 1, Visible: true}},
		Effects:  []ffmpeg.TimedEffect{{ID: "effect", Kind: "freeze", StartUS: 2e6, EndUS: 2500000}},
		Settings: Settings{Quality: "high", Format: "mp4", Background: "#111111"},
	}
	media := EndCardMedia{Ref: BrandingRef{Role: "end_card", AudioMode: "included", Version: 4}, VideoID: "utl", DurationUS: 20000000, Width: 1920, Height: 1080}
	snap := Snapshot{Document: d, Revision: 1}
	diff, ops, e := endCardPlan(snap, media, "replace", "")
	if e != nil || len(diff.Warnings) != 0 || SnapFrame(diff.Added.StartUS, 30) != boundary || diff.NewEndUS-diff.OldEndUS != -1000000 || diff.Added.DurationUS != 600*1000000/30 || diff.Cue != nil {
		t.Fatal(diff, e)
	}
	after, _, err := Apply(d, ops)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(Resolve(after)[:2], Resolve(d)[:2]) || len(after.Segments) != 3 || after.Segments[2].VideoID != "utl" {
		t.Fatal(after)
	}
	after.Segments[2] = d.Segments[2]
	if !reflect.DeepEqual(after, d) {
		t.Fatal("other content changed", after, d)
	}
	snap.Document.Segments[2].Branding = nil
	if _, _, e = endCardPlan(snap, media, "replace", ""); e == nil {
		t.Fatal("inferred unknown tail")
	}
	if _, _, e = endCardPlan(snap, media, "replace", "open"); e == nil {
		t.Fatal("non-final target")
	}
	diff, _, e = endCardPlan(snap, media, "replace", "old")
	if e != nil || SnapFrame(diff.Added.StartUS, 30) != boundary {
		t.Fatal(diff, e)
	}
	diff, ops, e = endCardPlan(snap, media, "append", "")
	if e != nil || len(ops) != 1 || SnapFrame(diff.Added.StartUS, 30) != boundary+21000000 {
		t.Fatal(diff, e)
	}
	media.Ref.AudioMode = "paired"
	media.CueVideoID = "wav"
	media.CueDurationUS = media.DurationUS
	diff, ops, e = endCardPlan(snap, media, "append", "")
	after, _, err = Apply(d, ops)
	if e != nil || err != nil || len(diff.Warnings) > 0 || len(after.Tracks) != 2 || after.Tracks[1].Clips[0].VideoID != "wav" {
		t.Fatal(diff, e, err)
	}
	media.Height = 1920
	media.CueDurationUS = 5e6
	snap.Document.TimingLinks = []Group{{ID: "linked", Members: []string{"content", "old"}}}
	snap.Document.Tracks[0].Clips[0].StartUS = boundary
	snap.Document.Captions[0].SegmentID = "old"
	diff, _, e = endCardPlan(snap, media, "replace", "old")
	if e != nil || len(diff.Warnings) < 5 {
		t.Fatal("expected aspect, audio, link, overlap and caption warnings", diff, e)
	}
}
