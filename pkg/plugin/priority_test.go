package plugin

import "testing"

func TestPriorityFreshMatchesClaimCutoff(t *testing.T) {
	// ClaimMLJob, ListMLQueue, ListRecentMLJobs, and claimParkedMLJobSQL
	// claim priority <= 40 newest-first. PromoteRecentArchiveJobs only
	// pulls rows at priority >= 200.
	if PriorityFresh != 40 {
		t.Fatalf("PriorityFresh=%d, SQL fresh band is <= 40", PriorityFresh)
	}
	if PriorityBackground != 200 {
		t.Fatalf("PriorityBackground=%d, SQL sweep band is >= 200", PriorityBackground)
	}
	if PriorityFresh >= PriorityBackground {
		t.Fatalf("fresh %d must sort before background %d", PriorityFresh, PriorityBackground)
	}
	if PriorityReleased <= PriorityFresh || PriorityReleased >= PriorityBackground {
		t.Fatalf("released %d must sit between fresh %d and background %d", PriorityReleased, PriorityFresh, PriorityBackground)
	}
	if LaneShortMaxSeconds != 90*60 || LaneMediumMaxSeconds != 4*60*60 {
		t.Fatalf("lane cutoffs drifted from 90m/4h")
	}
}

func TestDurationLane(t *testing.T) {
	short := int32(5400)
	overShort := int32(5401)
	medium := int32(14400)
	long := int32(14401)
	zero := int32(0)
	if DurationLane(nil) != "short" || DurationLane(&zero) != "short" || DurationLane(&short) != "short" {
		t.Fatal("short lane")
	}
	if DurationLane(&overShort) != "medium" || DurationLane(&medium) != "medium" {
		t.Fatal("medium lane")
	}
	if DurationLane(&long) != "long" {
		t.Fatal("long lane")
	}
}
