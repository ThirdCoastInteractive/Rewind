package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/vision"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestOpenIngestDoesNotRepairDurationOrRejectAWindow(t *testing.T) {
	through := 300.0
	open := &db.Video{IngestOpen: true, PlayableThrough: &through}
	if allowDurationRepair(open) {
		t.Fatal("open ingest would write duration_seconds")
	}
	if open.DurationSeconds != nil {
		t.Fatal("playable_through was copied into duration_seconds")
	}
	if !errors.Is(openDownloadWaitErr(open, false), vision.ErrYield) {
		t.Fatal("full-file pass should wait while the download is open")
	}
	if err := openDownloadWaitErr(open, true); err != nil {
		t.Fatal("ranged window was rejected while the download is open")
	}
	if allowDurationRepair(nil) || openDownloadWaitErr(nil, false) != nil {
		t.Fatal("nil video")
	}
	if !allowDurationRepair(&db.Video{}) {
		t.Fatal("closed video with no duration should still probe")
	}
	known := int32(90)
	closed := &db.Video{DurationSeconds: &known}
	if allowDurationRepair(closed) || openDownloadWaitErr(closed, false) != nil {
		t.Fatal("closed video changed open-ingest behavior")
	}
}

func TestResolveVideoPathUsesPublishedMP4NotSpool(t *testing.T) {
	orig := mediaProbeOK
	t.Cleanup(func() { mediaProbeOK = orig })
	plugin.Reset()
	t.Setenv("R2_PUBLIC_URL", "")
	t.Setenv("R2_SIGNING_SECRET", "")

	id := "11111111-1111-1111-1111-111111111111"
	root := t.TempDir()
	dir := filepath.Join(root, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	mp4 := filepath.Join(dir, id+".video.mp4")
	part := mp4 + ".part"
	ts := filepath.Join(dir, id+".video.ts")
	for _, path := range []string{mp4, part, ts} {
		if err := os.WriteFile(path, []byte("media"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	video := &db.Video{ID: openPG(t, id), VideoPath: &mp4}
	if got, cleanup := resolveVideoPath(context.Background(), video, root); got != mp4 {
		if cleanup != nil {
			cleanup()
		}
		t.Fatalf("path %q, want published mp4", got)
	}

	video.VideoPath = nil
	if got, cleanup := resolveVideoPath(context.Background(), video, root); got != mp4 {
		if cleanup != nil {
			cleanup()
		}
		t.Fatalf("fallback path %q, want mp4 not spool", got)
	}
	if err := os.Remove(mp4); err != nil {
		t.Fatal(err)
	}
	if got, _ := resolveVideoPath(context.Background(), video, root); got != "" {
		t.Fatalf("spool or unnamed ts was selected: %s", got)
	}

	video.VideoPath = &ts
	mediaProbeOK = func(context.Context, string) bool { return false }
	if got, _ := resolveVideoPath(context.Background(), video, root); got != "" {
		t.Fatalf("unreadable ts was selected: %s", got)
	}
	mediaProbeOK = func(context.Context, string) bool { return true }
	if got, _ := resolveVideoPath(context.Background(), video, root); got != ts {
		t.Fatalf("named ts path %q", got)
	}

	video.VideoPath = &part
	if got, _ := resolveVideoPath(context.Background(), video, root); got != "" {
		t.Fatalf("video_path spool was selected: %s", got)
	}
}

func openPG(t *testing.T, raw string) pgtype.UUID {
	t.Helper()
	var id pgtype.UUID
	if err := id.Scan(raw); err != nil {
		t.Fatal(err)
	}
	return id
}
