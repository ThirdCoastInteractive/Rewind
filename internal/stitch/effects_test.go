package stitch

import "testing"

func TestTimedEffectEdits(t *testing.T) {
	d := baseDoc()
	d.Segments = []Segment{{ID: "a", Type: "video", DurationUS: 2_000_000}, {ID: "b", Type: "video", StartUS: 2_000_000, DurationUS: 2_000_000}}
	d.AudioMarkers = []AudioMarker{{ID: "beat", Kind: MarkerDownbeat, TimeUS: 900000}}
	d.Segments[0].Transition = &Transition{Kind: "zoomin", DurationUS: 300000}
	if err := Validate(d); err == nil {
		t.Fatal("accepted a two-clip transition on the first segment")
	}
	d.Segments[0].Transition = nil
	put := Operation{Type: "upsert_effect", TargetID: "fx", Kind: "freeze", StartUS: 1000000, EndUS: 1500000, Parameter: "beat"}
	changed, _, err := Apply(d, []Operation{put})
	if err != nil || len(changed.Effects) != 1 || changed.Effects[0].StartUS != 900000 || changed.Effects[0].EndUS != 1400000 {
		t.Fatalf("beat placement: %v %v", changed.Effects, err)
	}
	put.Kind = "reverse"
	changed, _, err = Apply(changed, []Operation{put})
	if err != nil || len(changed.Effects) != 1 || changed.Effects[0].Kind != "reverse" {
		t.Fatal("replace", err)
	}
	put.TargetID = "overlap"
	if _, _, err := Apply(changed, []Operation{put}); err == nil {
		t.Fatal("accepted overlapping effects")
	}
	changed, _, err = Apply(changed, []Operation{{Type: "delete_effect", TargetID: "fx"}, {Type: "set_cut_transition", TargetID: "b", Transition: &Transition{Kind: "pixelize", DurationUS: 300000}}, {Type: "add_reaction_inset", Clip: &TrackClip{VideoID: "v", StartUS: 1000000, DurationUS: 6000000}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(changed.Effects) != 0 || changed.Segments[1].StartUS != 1700000 || changed.AudioMarkers[0].TimeUS != 900000 {
		t.Fatal("unexpected timeline", changed)
	}
	clip := changed.Tracks[0].Clips[0]
	if changed.Tracks[0].Kind != TrackVideo || clip.X <= 0 || clip.Width >= float64(d.Width) || clip.DurationUS != 2700000 || clip.GainDB != -60 {
		t.Fatal("inset", clip)
	}
}
