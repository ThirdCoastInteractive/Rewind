package stitch

import (
	"strings"
	"testing"
)

func trackDoc() Document {
	return Document{Version: 1, FPS: 30, Width: 1920, Height: 1080, Segments: []Segment{{
		ID: "talk", Type: "clip", VideoID: "show", StartUS: 0, DurationUS: 4_000_000,
	}}}
}

func TestBendAndEnvelope(t *testing.T) {
	if mid := Bend(0.5, 1); mid <= 0.5 {
		t.Fatalf("positive bend should rise, got %v", mid)
	}
	if mid := Bend(0.5, -1); mid >= 0.5 {
		t.Fatalf("negative bend should fall, got %v", mid)
	}
	if Bend(0.4, 0) != 0.4 {
		t.Fatal("zero curve should be linear")
	}
	points := []AutomationPoint{{TimeUS: 1_000_000, Value: -12}, {TimeUS: 3_000_000, Value: 0}}
	if got := EnvelopeDB(points, 0, 4); got != -12 {
		t.Fatalf("hold before first point: %v", got)
	}
	if got := EnvelopeDB(points, 9_000_000, 4); got != 0 {
		t.Fatalf("hold after last point: %v", got)
	}
	if got := EnvelopeDB(nil, 10, -3); got != -3 {
		t.Fatalf("empty envelope fallback: %v", got)
	}
}

func TestTrackSoloDoesNotSilenceOtherKinds(t *testing.T) {
	tracks := []Track{
		{ID: "music", Kind: TrackAudio, Solo: true},
		{ID: "bed", Kind: TrackAudio},
		{ID: "picture", Kind: TrackVideo},
	}
	if !TrackHeard(tracks, 0) || TrackHeard(tracks, 1) {
		t.Fatal("audio solo should isolate audio lanes only")
	}
	if !TrackShown(tracks, 2) || !TrackHeard(tracks, 2) {
		t.Fatal("video lane stays up when an audio lane is solo")
	}
	tracks[2].Mute = true
	if TrackShown(tracks, 2) {
		t.Fatal("mute hides a video lane")
	}
}

func TestTrackOverlapAndAutomationApply(t *testing.T) {
	doc := trackDoc()
	next, _, err := Apply(doc, []Operation{{
		Type: "add_track_clip",
		Clip: &TrackClip{VideoID: "song", StartUS: 0, SourceInUS: 0, DurationUS: 4_000_000, GainDB: -6},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(next.Tracks) != 1 || next.Tracks[0].Name != "Music" || next.Tracks[0].Kind != TrackAudio {
		t.Fatalf("empty track id should create Music: %+v", next.Tracks)
	}
	clipID := next.Tracks[0].Clips[0].ID
	if _, _, err := Apply(next, []Operation{{
		Type: "add_track_clip",
		Clip: &TrackClip{VideoID: "song", StartUS: 1_000_000, DurationUS: 1_000_000},
	}}); err == nil || !strings.Contains(err.Error(), "overlap") {
		t.Fatalf("overlap should fail, got %v", err)
	}
	curved, _, err := Apply(next, []Operation{{
		Type: "set_automation", TargetID: clipID, Parameter: "volume",
		Points: []AutomationPoint{{TimeUS: 0, Value: -18}, {TimeUS: 4_000_000, Value: -6, Curve: 0.4}},
	}, {
		Type: "set_eq", TargetID: clipID, Parameter: "eq:0", GainDB: floatPtr(-3),
	}})
	if err != nil {
		t.Fatal(err)
	}
	clip := curved.Tracks[0].Clips[0]
	if len(clip.Volume) != 2 || clip.EQ == nil || len(clip.EQ.Bands) != 8 || clip.EQ.Bands[0].RestGain() != -3 || clip.EQ.Bands[0].Freq != 80 {
		t.Fatalf("automation or eq did not land: %+v", clip)
	}
	chain := AudioFilterChain(clip, -6, -3)
	if !strings.Contains(chain, "volume=-15.0000dB") && !strings.Contains(chain, "volume=volume=") {
		t.Fatalf("expected the curved mix plus offsets, got %s", chain)
	}
	if !strings.Contains(chain, "volume=volume=") || !strings.Contains(chain, "bass=f=80.000") || !strings.Contains(chain, `enable='between(t\,`) {
		t.Fatalf("filter chain: %s", chain)
	}
	flat := TrackClip{GainDB: -6}
	if got := AudioFilterChain(flat, -6, -3); got != "volume=-15.0000dB" {
		t.Fatalf("constant gain: %s", got)
	}
	trimmed := TrimAutomation(clip.Volume, 1_000_000, 2_000_000)
	if len(trimmed) == 0 || trimmed[0].TimeUS != 0 {
		t.Fatalf("trim should keep the cut value at 0: %+v", trimmed)
	}
	picture, _, err := Apply(doc, []Operation{{
		Type: "add_track_clip", Kind: TrackVideo,
		Clip: &TrackClip{VideoID: "broll", DurationUS: 1_000_000},
	}})
	if err != nil || len(picture.Tracks) != 1 || picture.Tracks[0].Name != "Picture" {
		t.Fatalf("video destination: %+v %v", picture.Tracks, err)
	}
	cleared, _, err := Apply(curved, []Operation{{Type: "set_automation", TargetID: clipID, Parameter: "volume"}})
	if err != nil || len(cleared.Tracks[0].Clips[0].Volume) != 0 {
		t.Fatal("empty points should clear the curve")
	}
}

func TestDocumentEndIncludesTrackTail(t *testing.T) {
	doc := trackDoc()
	doc.Tracks = []Track{{ID: "music", Kind: TrackAudio, Name: "Music", Clips: []TrackClip{{
		ID: "bed", VideoID: "song", StartUS: 0, DurationUS: 8_000_000,
	}}}}
	if DocumentEndUS(doc) != 8_000_000 {
		t.Fatalf("end %d", DocumentEndUS(doc))
	}
	timeline, err := ProjectTimeline(doc, nil)
	if err != nil {
		t.Fatal(err)
	}
	if timeline.DurationUS != 8_000_000 || len(timeline.Tracks) != 1 || len(timeline.Tracks[0].Clips) != 1 {
		t.Fatalf("timeline %+v", timeline.Tracks)
	}
	if !timeline.Tracks[0].Heard || timeline.Tracks[0].Clips[0].SourceURL == "" {
		t.Fatalf("clip was not audible or had no source: %+v", timeline.Tracks[0])
	}
}

func floatPtr(v float64) *float64 { return &v }
