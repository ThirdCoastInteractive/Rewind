package diarize

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestDiarizeRegionsDoNotRequireAudioEvents(t *testing.T) {
	regions, fingerprint, err := LoadRegions(context.Background(), nil, pgtype.UUID{}, "media-fingerprint")
	if err != nil {
		t.Fatal(err)
	}
	if len(regions) != 0 {
		t.Fatalf("audio-independent diarization should scan the full file, got exclusions %+v", regions)
	}
	if got, want := fingerprint, diarizeRegionPolicy; got != want {
		t.Fatalf("fingerprint %q want %q", got, want)
	}
	current, err := CurrentAnalysisFingerprint(context.Background(), nil, pgtype.UUID{}, "media-fingerprint")
	if err != nil || current != fingerprint {
		t.Fatalf("current fingerprint=%q err=%v; want %q", current, err, fingerprint)
	}
}
