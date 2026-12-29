package stitch

import (
	"errors"
	"testing"
)

func TestFacecamAndWatchedWindowsFit(t *testing.T) {
	faces := FacecamWindows(16.0 / 9.0)
	watched := WatchedWindows()
	for _, c := range append(append([]TeaserCrop{}, faces...), watched...) {
		if err := (&TeaserLayout{Mode: TeaserLayoutSingleSpeaker, Crops: []TeaserCrop{c}}).Validate(); err != nil {
			t.Fatalf("window %+v: %v", c, err)
		}
	}
	if n := len(faces); n != 20 {
		t.Fatalf("facecam windows: %d", n)
	}
	wide := false
	for _, c := range faces {
		if c.Width >= 0.35 {
			wide = true
		}
	}
	if !wide {
		t.Fatal("missing wider host window")
	}
	if len(faces)+len(watched) > 32 {
		t.Fatalf("clip batch %d exceeds 32", len(faces)+len(watched))
	}
}

func TestScreenHostsRejectsTwoCrops(t *testing.T) {
	layout := TeaserLayout{Mode: TeaserLayoutScreenHosts, Crops: []TeaserCrop{
		{Width: 1, Height: .5},
		{Y: .5, Width: 1, Height: .5},
	}}
	if err := layout.Validate(); err == nil {
		t.Fatal("screen_hosts accepted 2 crops")
	}
	ok := TeaserLayout{Mode: TeaserLayoutScreenHosts, Crops: []TeaserCrop{
		{Width: 1, Height: .6},
		{Y: .6, Width: .5, Height: .4},
		{X: .5, Y: .6, Width: .5, Height: .4},
	}}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestContentBesideKeepsTheScreen(t *testing.T) {
	bl := TeaserCrop{X: 0.012, Y: 0.632, Width: 0.20, Height: 0.356}
	right, ok := ContentBeside(bl, 16.0/9.0)
	if !ok || right.X < 0.15 || right.Height < 0.9 {
		t.Fatalf("bottom-left cam should keep the screen to the right: %+v %v", right, ok)
	}
	bc := TeaserCrop{X: 0.40, Y: 0.632, Width: 0.20, Height: 0.356}
	above, ok := ContentBeside(bc, 16.0/9.0)
	if !ok || above.Y != 0 || above.Width != 1 || above.Height > 0.7 {
		t.Fatalf("bottom-center cam should keep the screen above: %+v %v", above, ok)
	}
}

func TestProposeStackUsesClipRegions(t *testing.T) {
	face := []RegionScore{
		{Crop: TeaserCrop{X: 0, Y: 0, Width: 0.2, Height: 0.3}, Face: 0.22, Content: 0.21},
		{Crop: TeaserCrop{X: 0.01, Y: 0.64, Width: 0.18, Height: 0.34}, Face: 0.31, Content: 0.16},
	}
	watch := []RegionScore{
		{Crop: TeaserCrop{X: 0, Y: 0, Width: 1, Height: 1}, Face: 0.2, Content: 0.28},
		{Crop: TeaserCrop{X: 0.28, Y: 0.02, Width: 0.64, Height: 0.90}, Face: 0.12, Content: 0.30},
	}
	got, err := ProposeStack(face, watch, 16.0/9.0, true, "")
	if err != nil || !got.Confident || got.ContentSource != "clip" {
		t.Fatalf("proposal: %+v %v", got, err)
	}
	if got.Layout.Crops[0].Y < 0.5 || got.Layout.Crops[1].X < 0.2 {
		t.Fatalf("crops: %+v", got.Layout.Crops)
	}
	flipped, err := ProposeStack(face, watch, 16.0/9.0, false, "")
	if err != nil || flipped.Layout.Crops[0].X < 0.2 || flipped.Layout.Crops[1].Y < 0.5 {
		t.Fatalf("bottom face: %+v %v", flipped, err)
	}
}

func TestProposeStackRefusesAFlatGuess(t *testing.T) {
	face := []RegionScore{
		{Crop: TeaserCrop{X: 0.01, Y: 0.64, Width: 0.18, Height: 0.34}, Face: 0.20, Content: 0.19},
		{Crop: TeaserCrop{X: 0.80, Y: 0.64, Width: 0.18, Height: 0.34}, Face: 0.195, Content: 0.19},
	}
	got, err := ProposeStack(face, nil, 16.0/9.0, true, "")
	if err != nil || got.Confident || got.ContentSource == "clip" {
		t.Fatalf("flat guess should not be confident: %+v %v", got, err)
	}
}

func TestExpandCropStaysInsideFrame(t *testing.T) {
	edge := TeaserCrop{X: 0.9, Y: 0.82, Width: 0.1, Height: 0.16}
	got := ExpandCrop(edge, 16.0/9.0, 0.12)
	if err := (&TeaserLayout{Mode: TeaserLayoutSingleSpeaker, Crops: []TeaserCrop{got}}).Validate(); err != nil {
		t.Fatalf("expanded crop left the frame: %+v %v", got, err)
	}
	mid := TeaserCrop{X: 0.4, Y: 0.4, Width: 0.2, Height: 0.2}
	grown := ExpandCrop(mid, 16.0/9.0, 0.12)
	if grown.Width < mid.Width*1.1 || grown.Height < mid.Height*1.1 {
		t.Fatalf("expected about 12%% growth: %+v", grown)
	}
	if err := (&TeaserLayout{Mode: TeaserLayoutSingleSpeaker, Crops: []TeaserCrop{grown}}).Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestProposeScreenHostsOrdersScreenFirst(t *testing.T) {
	hostA := TeaserCrop{X: 0.01, Y: 0.62, Width: 0.22, Height: 0.36}
	hostB := TeaserCrop{X: 0.74, Y: 0.62, Width: 0.22, Height: 0.36}
	near := TeaserCrop{X: 0.04, Y: 0.64, Width: 0.24, Height: 0.32}
	screen := TeaserCrop{X: 0.20, Y: 0.02, Width: 0.60, Height: 0.50}
	face := []RegionScore{
		{Crop: hostA, Face: 0.42, Content: 0.05},
		{Crop: near, Face: 0.36, Content: 0.04},
		{Crop: hostB, Face: 0.22, Content: 0.04},
	}
	watch := []RegionScore{
		{Crop: TeaserCrop{X: 0, Y: 0, Width: 1, Height: 1}, Face: 0.05, Content: 0.90},
		{Crop: screen, Face: 0.04, Content: 0.45},
	}
	got, err := ProposeScreenHosts(face, watch, 16.0/9.0)
	if err != nil || !got.Confident || got.ContentSource != "clip" || got.Layout.Mode != TeaserLayoutScreenHosts {
		t.Fatalf("proposal: %+v %v", got, err)
	}
	if len(got.Layout.Crops) != 3 {
		t.Fatalf("crops: %+v", got.Layout.Crops)
	}
	if got.Layout.Crops[0].X < 0.15 || got.Layout.Crops[0].Y > 0.1 || got.Layout.Crops[0].Width < 0.5 {
		t.Fatalf("screen should be first: %+v", got.Layout.Crops[0])
	}
	if got.Layout.Crops[1].X > 0.1 || got.Layout.Crops[1].Y < 0.5 || got.Layout.Crops[1].Width <= hostA.Width {
		t.Fatalf("host A: %+v", got.Layout.Crops[1])
	}
	if got.Layout.Crops[2].X < 0.6 || got.Layout.Crops[2].Width <= hostB.Width {
		t.Fatalf("host B should be the far host: %+v", got.Layout.Crops[2])
	}
}

func TestStackNamesSplitAndHosts(t *testing.T) {
	face := []RegionScore{
		{Crop: TeaserCrop{X: 0.01, Y: 0.64, Width: 0.18, Height: 0.34}, Face: 0.31, Content: 0.16},
		{Crop: TeaserCrop{X: 0.74, Y: 0.62, Width: 0.22, Height: 0.36}, Face: 0.22, Content: 0.04},
	}
	watch := []RegionScore{
		{Crop: TeaserCrop{X: 0.28, Y: 0.02, Width: 0.64, Height: 0.50}, Face: 0.12, Content: 0.30},
	}
	got, err := ProposeStack(face, watch, 16.0/9.0, false, "")
	if err != nil || got.Layout.Split != "50/50" {
		t.Fatalf("default split: %+v %v", got.Layout, err)
	}
	if got.Layout.Crops[0].Name != "screen" || got.Layout.Crops[1].Name != "host" {
		t.Fatalf("two-pane names: %+v", got.Layout.Crops)
	}
	if got.Layout.Crops[1].Width <= face[0].Crop.Width {
		t.Fatalf("host crop should stay expanded: %+v", got.Layout.Crops[1])
	}
	wide, err := ProposeStack(face, watch, 16.0/9.0, true, "60/40")
	if err != nil || wide.Layout.Split != "60/40" || wide.Layout.Crops[0].Name != "host" || wide.Layout.Crops[1].Name != "screen" {
		t.Fatalf("60/40: %+v %v", wide.Layout, err)
	}
	if _, err := ProposeStack(face, watch, 16.0/9.0, true, "90/10"); err == nil {
		t.Fatal("accepted out-of-range split")
	}
	for input, want := range map[string]string{"35/65": "35/65", "40/60": "40/60", "50": "50/50"} {
		got, err := ProposeStack(face, watch, 16.0/9.0, true, input)
		if err != nil || got.Layout.Split != want {
			t.Fatalf("split %q = %q err=%v, want %q", input, got.Layout.Split, err, want)
		}
	}
	cam, err := ProposeStack(face, watch, 16.0/9.0, true, "cam_top_pip")
	if err != nil || cam.Layout.Split == "cam_top_pip" || cam.Layout.Split == "" {
		t.Fatalf("cam_top_pip was not resolved from face crop: %+v err=%v", cam.Layout, err)
	}
	hosts, err := ProposeScreenHosts(face, watch, 16.0/9.0)
	if err != nil || hosts.Layout.Mode != TeaserLayoutScreenHosts || hosts.Layout.Split != "" {
		t.Fatalf("three panes: %+v %v", hosts.Layout, err)
	}
	if len(hosts.Layout.Crops) != 3 || hosts.Layout.Crops[0].Name != "screen" || hosts.Layout.Crops[1].Name != "host_a" || hosts.Layout.Crops[2].Name != "host_b" {
		t.Fatalf("three-pane names: %+v", hosts.Layout.Crops)
	}
}

func TestProposeScreenHostsRejectsOverlappingSecond(t *testing.T) {
	host := TeaserCrop{X: 0.02, Y: 0.60, Width: 0.30, Height: 0.36}
	overlap := TeaserCrop{X: 0.08, Y: 0.62, Width: 0.28, Height: 0.34}
	if overlapOn(host, overlap) < 0.25 {
		t.Fatalf("fixture overlap %v", overlapOn(host, overlap))
	}
	farWeak := TeaserCrop{X: 0.74, Y: 0.62, Width: 0.22, Height: 0.36}
	face := []RegionScore{
		{Crop: host, Face: 0.40, Content: 0.05},
		{Crop: overlap, Face: 0.30, Content: 0.05},
		{Crop: farWeak, Face: 0.10, Content: 0.10},
	}
	_, err := ProposeScreenHosts(face, nil, 16.0/9.0)
	if !errors.Is(err, ErrNoSecondHost) {
		t.Fatalf("expected no second host, got %v", err)
	}
}
