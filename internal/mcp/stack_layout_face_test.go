package mcp

import (
	"testing"

	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/vision"
)

func TestStoredFacePicksTheWindowThatContainsIt(t *testing.T) {
	pred := vision.Prediction{
		Width: 1920, Height: 1080,
		Faces: []vision.Face{{
			Box:   map[string]int{"x1": 1600, "y1": 780, "x2": 1860, "y2": 1040},
			Score: 0.95,
		}},
	}
	proposal, err := scoreStackFromStoredFaces(pred, "2", false, "50/50")
	if err != nil {
		t.Fatal(err)
	}
	if proposal.ContentSource != "stored_faces" {
		t.Fatalf("source: %s", proposal.ContentSource)
	}
	if !hostLayoutHasDetectedFaces(pred, proposal.Layout, pred.Width, pred.Height) {
		t.Fatal("stored face was not inside the proposed host crop")
	}
}

func TestHostLayoutRequiresEntireDetectedFaceInsideCrop(t *testing.T) {
	crop := stitch.TeaserCrop{X: .8, Y: .7, Width: .19, Height: .28, Name: "host"}
	layout := stitch.TeaserLayout{Mode: stitch.TeaserLayoutTwoSpeakers, Fit: "contain", Crops: []stitch.TeaserCrop{crop, {Width: 1, Height: 1, Name: "screen"}}}
	face := vision.Face{Box: map[string]int{"x1": 840, "y1": 760, "x2": 900, "y2": 820}, Score: .9}
	if !hostLayoutHasDetectedFaces(vision.Prediction{Faces: []vision.Face{face}}, layout, 1000, 1000) {
		t.Fatal("corner face inside host crop was rejected")
	}
	outside := vision.Face{Box: map[string]int{"x1": 100, "y1": 100, "x2": 150, "y2": 150}, Score: .99}
	if hostLayoutHasDetectedFaces(vision.Prediction{Faces: []vision.Face{outside}}, layout, 1000, 1000) {
		t.Fatal("face outside proposed host crop was accepted")
	}
	straddling := vision.Face{Box: map[string]int{"x1": 790, "y1": 760, "x2": 850, "y2": 820}, Score: .99}
	if hostLayoutHasDetectedFaces(vision.Prediction{Faces: []vision.Face{straddling}}, layout, 1000, 1000) {
		t.Fatal("face overlapping but not contained by proposed crop was accepted")
	}
	if hostLayoutHasDetectedFaces(vision.Prediction{}, layout, 1000, 1000) {
		t.Fatal("missing face detection was accepted")
	}
}

func TestScreenHostsNeedDistinctDetectedFacesInBothHostCrops(t *testing.T) {
	layout := stitch.TeaserLayout{Mode: stitch.TeaserLayoutScreenHosts, Fit: "contain", Crops: []stitch.TeaserCrop{
		{X: 0, Y: 0, Width: 1, Height: .5, Name: "screen"},
		{X: .02, Y: .6, Width: .2, Height: .35, Name: "host_a"},
		{X: .75, Y: .6, Width: .2, Height: .35, Name: "host_b"},
	}}
	a := vision.Face{Box: map[string]int{"x1": 20, "y1": 650, "x2": 100, "y2": 750}, Score: .95}
	b := vision.Face{Box: map[string]int{"x1": 770, "y1": 650, "x2": 850, "y2": 750}, Score: .93}
	if !hostLayoutHasDetectedFaces(vision.Prediction{Faces: []vision.Face{a, b}}, layout, 1000, 1000) {
		t.Fatal("two distinct host faces were rejected")
	}
	if hostLayoutHasDetectedFaces(vision.Prediction{Faces: []vision.Face{a}}, layout, 1000, 1000) {
		t.Fatal("one face was reused for both hosts")
	}
}
