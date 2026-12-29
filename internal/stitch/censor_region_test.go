package stitch

import (
	"strings"
	"testing"
)

func TestCensorRegionPictureEffects(t *testing.T) {
	t.Run("blur rectangle", func(t *testing.T) {
		d := baseDoc()
		d.Overlays = append(d.Overlays, censorRect("blur-box", "rectangle", "blur", 8))
		if err := Validate(d); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("pixelate fraction", func(t *testing.T) {
		d := baseDoc()
		d.Overlays = append(d.Overlays, censorRect("block", "rect", "pixelate", 16.5))
		err := Validate(d)
		if err == nil || !strings.Contains(err.Error(), "block") || !strings.Contains(err.Error(), "whole number") {
			t.Fatal(err)
		}
	})

	t.Run("delogo ellipse", func(t *testing.T) {
		d := baseDoc()
		d.Overlays = append(d.Overlays, censorRect("name-bug", "ellipse", "delogo", 99.5))
		err := Validate(d)
		if err == nil || !strings.Contains(err.Error(), "name-bug") || !strings.Contains(err.Error(), "delogo") {
			t.Fatal(err)
		}
	})

	t.Run("delogo rectangle ignores amount", func(t *testing.T) {
		d := baseDoc()
		d.Overlays = append(d.Overlays, censorRect("smear", "rect", "delogo", 99.5))
		if err := Validate(d); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("polygon bounds", func(t *testing.T) {
		d := baseDoc()
		d.Overlays = append(d.Overlays, Overlay{
			ID: "poly", Kind: "polygon", StartUS: 0, EndUS: 1_000_000, Opacity: 1,
			X: 10, Y: 20, Width: 100, Height: 60,
			Effect: "mosaic", Amount: 8,
			Points: []Point{{X: 10, Y: 20}, {X: 110, Y: 40}, {X: 30, Y: 80}},
		})
		if err := Validate(d); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("keyframe outside", func(t *testing.T) {
		d := baseDoc()
		box := censorRect("walk", "rectangle", "blur", 4)
		box.Keyframes = []OverlayKeyframe{
			{AtUS: 0, X: 40, Y: 50},
			{AtUS: 500_000, X: 1900, Y: 50},
		}
		d.Overlays = append(d.Overlays, box)
		err := Validate(d)
		if err == nil || !strings.Contains(err.Error(), "walk") || !strings.Contains(err.Error(), "inside the frame") {
			t.Fatal(err)
		}
	})

	t.Run("polygon keyframe uses bounds", func(t *testing.T) {
		d := baseDoc()
		d.Overlays = append(d.Overlays, Overlay{
			ID: "poly-walk", Kind: "polygon", StartUS: 0, EndUS: 1_000_000, Opacity: 1,
			X: 0, Y: 0, Width: 99, Height: 50,
			Effect: "blur", Amount: 4,
			Points:    []Point{{X: 0, Y: 0}, {X: 100, Y: 0}, {X: 0, Y: 50}},
			Keyframes: []OverlayKeyframe{{AtUS: 10, X: 1821, Y: 0}},
		})
		err := Validate(d)
		if err == nil || !strings.Contains(err.Error(), "poly-walk") || !strings.Contains(err.Error(), "inside the frame") {
			t.Fatal(err)
		}
	})

	t.Run("text keyframe", func(t *testing.T) {
		d := baseDoc()
		d.Overlays[0].ID = "text-layer"
		d.Overlays[0].Keyframes = []OverlayKeyframe{{AtUS: 1_000, X: 10, Y: 10}}
		err := Validate(d)
		if err == nil || !strings.Contains(err.Error(), "text-layer") || !strings.Contains(err.Error(), "keyframes require a picture effect") {
			t.Fatal(err)
		}
	})
}

func TestCensorRegionUnlockKeepsPicture(t *testing.T) {
	d := baseDoc()
	box := censorRect("censor", "rectangle", "blur", 8)
	box.Locked = true
	box.Points = []Point{{X: 1, Y: 2}, {X: 3, Y: 4}}
	box.Keyframes = []OverlayKeyframe{{AtUS: 10, X: 40, Y: 50}}
	d.Overlays = append(d.Overlays, box)

	unlock := box
	unlock.Locked = false
	unlock.Text = "name"
	n, _, err := Apply(d, []Operation{{Type: "upsert_overlay", Overlay: &unlock}})
	if err != nil || len(n.Overlays) != 2 || n.Overlays[1].Locked || n.Overlays[1].Text != "name" || n.Overlays[1].Effect != "blur" {
		t.Fatalf("unlock: %#v %v", n.Overlays, err)
	}

	reject := func(next Overlay) {
		t.Helper()
		if _, _, err := Apply(d, []Operation{{Type: "upsert_overlay", Overlay: &next}}); err == nil || !strings.Contains(err.Error(), "unlock cannot change geometry") {
			t.Fatalf("changed %#v: %v", next, err)
		}
	}
	effect := box
	effect.Locked = false
	effect.Effect = "pixelate"
	effect.Amount = 8
	reject(effect)
	amount := box
	amount.Locked = false
	amount.Amount = 9
	reject(amount)
	points := box
	points.Locked = false
	points.Points = []Point{{X: 1, Y: 2}}
	reject(points)
	frames := box
	frames.Locked = false
	frames.Keyframes = []OverlayKeyframe{{AtUS: 10, X: 48, Y: 50}}
	reject(frames)
}

func TestMovePictureEffectPreservesPath(t *testing.T) {
	d := baseDoc()
	p := censorRect("mask", "polygon", "mosaic", 8)
	p.Points = []Point{{10, 20}, {70, 20}, {30, 60}}
	if err := p.FitPolygonBounds(); err != nil || p.X != 10 || p.Y != 20 || p.Width != 60 || p.Height != 40 {
		t.Fatalf("fit: %+v %v", p, err)
	}
	p.Keyframes = []OverlayKeyframe{{AtUS: 250_000, X: 70, Y: 80}}
	d.Overlays = append(d.Overlays, p)
	d.PositionGroups = []Group{{ID: "g", Members: []string{"o", "mask"}}}
	out, _, err := Apply(d, []Operation{
		{Type: "move_overlay", TargetID: "o", DeltaX: 5, DeltaY: 15},
		{Type: "move_item", TargetID: "mask", DeltaUS: 2_000_000},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := out.Overlays[1]
	if got.X != 15 || got.Y != 35 || got.Points[1] != (Point{75, 35}) ||
		got.Keyframes[0] != (OverlayKeyframe{AtUS: 2_250_000, X: 75, Y: 95}) {
		t.Fatalf("moved mask: %+v", got)
	}
	if p.Points[1].X != 70 || p.Keyframes[0].AtUS != 250_000 {
		t.Fatal("mutated original overlay")
	}
}

func TestTransitionKindsAppendsPictureFades(t *testing.T) {
	got := TransitionKinds()
	want := []string{"fade", "fade_black", "smoothleft", "smoothright", "zoomin", "pixelize", "wipeleft", "wiperight", "circleopen", "dissolve", "slideup", "radial", "hblur", "squeezeh"}
	if len(got) != len(want) {
		t.Fatalf("kinds: %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("kinds: %v", got)
		}
	}
}

func censorRect(id, kind, effect string, amount float64) Overlay {
	return Overlay{
		ID: id, Kind: kind, StartUS: 0, EndUS: 1_000_000, Opacity: 1,
		X: 40, Y: 50, Width: 120, Height: 80,
		Effect: effect, Amount: amount,
	}
}
