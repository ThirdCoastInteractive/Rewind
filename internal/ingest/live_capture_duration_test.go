package ingest

import "testing"

func TestDurationUnsetWhileDownloadOpen(t *testing.T) {
	known := int32(3600)
	if got := durationSecondsWhileOpen(&known); got != nil {
		t.Fatalf("open capture wrote duration_seconds=%v", *got)
	}
	if got := durationSecondsWhileOpen(nil); got != nil {
		t.Fatalf("open capture wrote duration_seconds=%v", *got)
	}
}
