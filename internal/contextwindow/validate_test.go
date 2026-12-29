package contextwindow

import (
	"testing"

	"thirdcoast.systems/rewind/internal/db"
)

func TestOpenContextBoundFollowsPlayableClock(t *testing.T) {
	old, through := int32(33623), 47334.334
	v := &db.Video{IngestOpen: true, DurationSeconds: &old, PlayableThrough: &through}
	if err := ValidateForVideo(47000, through, "recent", v); err != nil {
		t.Fatal(err)
	}
	if ValidateForVideo(47000, through+0.001, "future", v) == nil {
		t.Fatal("accepted unplayable range")
	}
	v.PlayableThrough = nil
	if ValidateForVideo(0, 10, "unpublished", v) == nil {
		t.Fatal("accepted unpublished video")
	}
	v.IngestOpen = false
	if ValidateForVideo(47000, through, "archived", v) == nil {
		t.Fatal("closed file ignored final duration")
	}
}

func TestValidateDurationBounds(t *testing.T) {
	d := int32(10)
	if err := Validate(0, 5, "ok", &d); err != nil {
		t.Fatal(err)
	}
	if err := Validate(0, 11, "ok", &d); err == nil {
		t.Fatal("expected duration overflow")
	}
	if err := Validate(0, 5, "  ", &d); err == nil {
		t.Fatal("expected empty title")
	}
	if err := Validate(5, 5, "ok", &d); err == nil {
		t.Fatal("expected empty range")
	}
}
