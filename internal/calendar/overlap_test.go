package calendar

import "testing"

func TestSharedEndCardIsNotADuplicate(t *testing.T) {
	card := span{video: "card", a: 0, b: 6e6}
	mine := []span{{video: "episode-a", a: 0, b: 600e6}, card}
	posted := []span{{video: "episode-b", a: 0, b: 900e6}, card}
	if rangesOverlap(mine, posted) {
		t.Fatal("shared end card marked a duplicate")
	}
}

func TestContainedFootageIsFullOverlap(t *testing.T) {
	// The fraction is still the checked project's own time. A portrait short
	// cut from a posted landscape episode is dropped later, in
	// stitch_footage_overlap, because that cut is supposed to exist.
	mine := []span{{video: "episode", a: 100e6, b: 130e6}}
	posted := []span{{video: "episode", a: 0, b: 600e6}}
	if !rangesOverlap(mine, posted) {
		t.Fatal("footage contained by a longer range did not count as full overlap")
	}
}

func TestLongProjectContainingAPostedShortIsNotADuplicate(t *testing.T) {
	mine := []span{{video: "episode", a: 0, b: 600e6}, {video: "other", a: 0, b: 600e6}}
	posted := []span{{video: "episode", a: 0, b: 30e6}}
	if rangesOverlap(mine, posted) {
		t.Fatal("long project containing a short posted clip was marked a duplicate")
	}
}

func TestMajorityOfThisProjectOverlaps(t *testing.T) {
	mine := []span{{video: "episode", a: 0, b: 100}}
	half := []span{{video: "episode", a: 50, b: 150}}
	if rangesOverlap(mine, half) {
		t.Fatal("exactly half of this project should not qualify")
	}
	most := []span{{video: "episode", a: 40, b: 140}}
	if !rangesOverlap(mine, most) {
		t.Fatal("majority of this project should qualify")
	}
}

func TestOverlapClassThresholds(t *testing.T) {
	if overlapClass(0.5, 89_999_999) != "none" {
		t.Fatal("exactly half, under 90 seconds, is not a warning or a block")
	}
	if overlapClass(0.5, duplicateWarnUS) != "warn" {
		t.Fatal("90 seconds at exactly half should warn")
	}
	if overlapClass(0.2, duplicateWarnUS) != "warn" {
		t.Fatal("90 seconds below half should warn")
	}
	if overlapClass(0.5+1e-12, 1_000_000) != "block" {
		t.Fatal("more than half should block even when the share is short")
	}
	if overlapClass(0, 0) != "none" {
		t.Fatal("empty share should be none")
	}
}

func TestSharedDurationLabel(t *testing.T) {
	cases := []struct {
		us   int64
		want string
	}{
		{0, "0s"},
		{45_400_000, "45s"},
		{89_000_000, "89s"},
		{90_000_000, "1m 30s"},
		{120_000_000, "2m"},
		{121_000_000, "2m 1s"},
	}
	for _, tc := range cases {
		if got := SharedDurationLabel(tc.us); got != tc.want {
			t.Fatalf("SharedDurationLabel(%d) = %q, want %q", tc.us, got, tc.want)
		}
	}
}

func TestOverlapLinkCopy(t *testing.T) {
	block := FootageOverlap{ProjectID: "posted", VideoTitle: "Episode", OverlapUS: 120_000_000, Blocks: true}
	label, kind := OverlapLink(block, "Show")
	if kind != "block" || label != "Duplicate of Show (2m shared)" {
		t.Fatalf("block link: %s %s", kind, label)
	}
	warn := FootageOverlap{VideoTitle: "Episode", OverlapUS: 90_000_000}
	label, kind = OverlapLink(warn, "")
	if kind != "warn" || label != "Shares 1m 30s with Episode" {
		t.Fatalf("warn link: %s %s", kind, label)
	}
	label, kind = OverlapLink(FootageOverlap{OverlapUS: 90_000_000}, "  ")
	if kind != "warn" || label != "Shares 1m 30s with a posted upload" {
		t.Fatalf("fallback link: %s %s", kind, label)
	}
	if DuplicateLabelWithoutDuration("") != "Duplicate of a posted upload" {
		t.Fatal(DuplicateLabelWithoutDuration(""))
	}
	if DuplicateLabelWithoutDuration("Show") != "Duplicate of Show" {
		t.Fatal(DuplicateLabelWithoutDuration("Show"))
	}
}

func TestUnsortedSpansDoNotFillGaps(t *testing.T) {
	messy := []span{
		{video: "episode", a: 0, b: 10},
		{video: "episode", a: 1000, b: 1100},
		{video: "episode", a: 500, b: 600},
	}
	gap := []span{{video: "episode", a: 100, b: 200}}
	if overlapFraction(messy, gap) != 0 {
		t.Fatalf("gap counted as overlap: %v", overlapFraction(messy, gap))
	}
	got := mergeSpans(messy)
	if len(got) != 3 || got[0].a != 0 || got[0].b != 10 || got[1].a != 500 || got[1].b != 600 || got[2].a != 1000 || got[2].b != 1100 {
		t.Fatalf("merged %#v", got)
	}
}
