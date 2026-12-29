package ingest

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/db"
)

func TestArchiveTailBackoffBoundToIdentity(t *testing.T) {
	row := &db.NextArchiveTailRow{Digest: "source", Expected: "400"}
	now := time.Unix(1, 0)
	for i := 1; i <= 3; i++ {
		got := nextTailMarker(row, archiveTailResult{State: "retry"}, now)
		if got.Attempts != i || (i == 3) != (got.State == "review") || (i < 3) != (got.After != "") {
			t.Fatalf("attempt %d: %#v", i, got)
		}
		b, _ := json.Marshal(got)
		if err := json.Unmarshal(b, &row.Previous); err != nil {
			t.Fatal(err)
		}
	}
	row.Digest = "new"
	got := nextTailMarker(row, archiveTailResult{State: "retry"}, now)
	if got.Attempts != 1 || got.State != "retry" {
		t.Fatalf("new source inherited cap: %#v", got)
	}
}

func TestPreserveReplayAcrossReplacement(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	old := filepath.Join(root, "source.mp4")
	backup := filepath.Join(root, "source.bak")
	candidate := filepath.Join(root, "candidate.mp4")
	for name, body := range map[string]string{old: "prefix", candidate: "full movie"} {
		if err := os.WriteFile(name, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	expected, err := tailFileHash(ctx, old)
	if err != nil {
		t.Fatal(err)
	}
	if err := preserveReplay(ctx, old, backup, expected); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(candidate, old); err != nil {
		t.Fatal(err)
	}
	if err := preserveReplay(ctx, old, backup, "wrong"); err == nil {
		t.Fatal("accepted unrelated backup")
	}
	cleanTailWork(root)
	original, err := os.ReadFile(backup)
	if err != nil || string(original) != "prefix" {
		t.Fatalf("original lost: %v", err)
	}
}
