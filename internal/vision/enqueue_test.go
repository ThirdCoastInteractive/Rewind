package vision

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestIndexRangeAcceptsQuotedSeconds(t *testing.T) {
	var in IndexRange
	if err := json.Unmarshal([]byte(`{"video_id":"aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa","start":"0","end":"30","dense":true}`), &in); err != nil {
		t.Fatal(err)
	}
	if float64(in.Start) != 0 || float64(in.End) != 30 || !in.Dense {
		t.Fatalf("%+v", in)
	}
}

func TestIndexCovers(t *testing.T) {
	if !IndexCovers("abc", "abc") {
		t.Fatal("matching asset fingerprints are covered")
	}
	if IndexCovers("", "abc") || IndexCovers("abc", "def") || IndexCovers("  ", "abc") {
		t.Fatal("blank or different fingerprints are not covered")
	}
}

func TestEnqueueFingerprintSkipsEmptyDigest(t *testing.T) {
	if err := EnqueueFingerprint(context.Background(), nil, pgtype.UUID{}, ""); err != nil {
		t.Fatal(err)
	}
	if err := EnqueueFingerprint(context.Background(), nil, pgtype.UUID{}, "  "); err != nil {
		t.Fatal(err)
	}
}
