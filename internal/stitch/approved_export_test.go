package stitch

import "testing"

func TestApprovedCaptionMode(t *testing.T) {
	if got := ApprovedCaptionMode(1920, 1080, "burn"); got != "none" {
		t.Fatalf("landscape %q", got)
	}
	if got := ApprovedCaptionMode(1080, 1080, "burn"); got != "none" {
		t.Fatalf("square %q", got)
	}
	if got := ApprovedCaptionMode(0, 0, "burn"); got != "none" {
		t.Fatalf("missing dimensions %q", got)
	}
	if got := ApprovedCaptionMode(1080, 1920, "none"); got != "none" {
		t.Fatalf("portrait saved mode %q", got)
	}
	if got := ApprovedCaptionMode(1080, 1920, ""); got != "burn" {
		t.Fatalf("portrait default %q", got)
	}
}
