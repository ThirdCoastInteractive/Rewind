package mcp

import (
	"math"
	"testing"

	"thirdcoast.systems/rewind/internal/stitch"
)

func TestStackSampleTimes(t *testing.T) {
	got := stackSampleTimes(10)
	want := []float64{8, 10, 12}
	if len(got) != len(want) {
		t.Fatalf("times %v", got)
	}
	for i := range want {
		if math.Abs(got[i]-want[i]) > 1e-9 {
			t.Fatalf("times %v", got)
		}
	}
	got = stackSampleTimes(1)
	want = []float64{0, 1, 3}
	if len(got) != len(want) {
		t.Fatalf("clamped %v", got)
	}
	for i := range want {
		if math.Abs(got[i]-want[i]) > 1e-9 {
			t.Fatalf("clamped %v", got)
		}
	}
	got = stackSampleTimes(0.02)
	if len(got) != 2 || got[0] != 0 || math.Abs(got[1]-2.02) > 1e-9 {
		t.Fatalf("deduped %v", got)
	}
}

func TestHostCropsDisagree(t *testing.T) {
	a := stitch.TeaserLayout{Crops: []stitch.TeaserCrop{{Name: "screen", X: 0, Y: 0}, {Name: "host", X: 0.1, Y: 0.2}}}
	b := stitch.TeaserLayout{Crops: []stitch.TeaserCrop{{Name: "screen"}, {Name: "host", X: 0.2, Y: 0.2}}}
	if !hostCropsDisagree([]stitch.TeaserLayout{a, b}) {
		t.Fatal("expected host x disagreement")
	}
	b.Crops[1].X = 0.14
	if hostCropsDisagree([]stitch.TeaserLayout{a, b}) {
		t.Fatal("0.04 is inside the 0.05 band")
	}
	c := stitch.TeaserLayout{Crops: []stitch.TeaserCrop{{Name: "host_a", X: 0.1, Y: 0.3}}}
	if !hostCropsDisagree([]stitch.TeaserLayout{a, c}) {
		t.Fatal("expected host_a y disagreement")
	}
}
