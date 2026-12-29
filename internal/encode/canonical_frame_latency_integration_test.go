//go:build integration

package encode

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

// TestCanonicalFrameLatency compares the direct renderer with the queued worker
// on disposable database rows and temporary media. Keep the same 90-second 1080p
// source, deep timeline seek, caption, and overlay for future measurements.
func TestCanonicalFrameLatency(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	p, err := application.OpenDBPoolWithRetry(ctx, config.Config{DatabaseDSN: "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable", DatabaseRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	dbc := &db.DatabaseConnection{Pool: p}
	if err := dbc.Migrate(ctx); err != nil {
		p.Close()
		t.Fatal(err)
	}
	owner := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	project := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	video := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := p.Exec(ctx, "INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)", owner, owner.String(), owner.String()+"@frame-latency-test"); err != nil {
		p.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = p.Exec(context.Background(), "DELETE FROM users WHERE id=$1", owner)
		p.Close()
	})
	if _, err := p.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title) VALUES($1,$2,$3,'frame latency fixture')", video, "frame-latency-"+video.String(), owner); err != nil {
		t.Fatal(err)
	}
	downloads, exports := t.TempDir(), t.TempDir()
	videoDir := filepath.Join(downloads, video.String())
	if err := os.MkdirAll(videoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(videoDir, video.String()+".video.mp4")
	ffmpeg := workerTool(t, "ffmpeg")
	workerRun(t, ffmpeg, "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i", "color=c=0x204060:s=1920x1080:r=24:d=90", "-t", "90", "-c:v", "libx264", "-preset", "ultrafast", "-crf", "28", "-pix_fmt", "yuv420p", input)
	const frameUS = int64(75_000_000)
	doc := stitch.Document{
		Version: stitch.CurrentVersion, Title: "frame latency fixture", FPS: 24, Width: 1920, Height: 1080,
		Segments: []stitch.Segment{{ID: "source", Type: "video", VideoID: video.String(), StartUS: 0, SourceInUS: 0, DurationUS: 90_000_000}},
		Captions: []stitch.Caption{{ID: "caption", SegmentID: "source", Text: "FRAME LATENCY", StartUS: 74_500_000, EndUS: 76_000_000, Alignment: "valid", Style: stitch.CaptionStyle{Font: "Tomorrow", FontSize: 48, Color: "#ffffff", X: 960, Y: 900}}},
		Overlays: []stitch.Overlay{{ID: "overlay", Kind: "rectangle", X: 90, Y: 90, Width: 100, Height: 100, Color: "#ff2020", Background: "#ff2020", Opacity: 1, StartUS: 74_000_000, EndUS: 76_500_000, Visible: true, Z: 1}},
	}
	if err := stitch.Validate(doc); err != nil {
		t.Fatal(err)
	}
	docJSON, _ := json.Marshal(doc)
	if _, err := p.Exec(ctx, "INSERT INTO stitch_projects(id,created_by,title,segments,global_filters,document,document_version,revision,editor_enabled) VALUES($1,$2,$3,'[]','[]',$4,$5,0,true)", project, owner, doc.Title, docJSON, stitch.CurrentVersion); err != nil {
		t.Fatal(err)
	}
	store := stitch.NewStore(dbc)
	job, err := store.QueueFrame(ctx, owner, project, 0, "frame-latency-baseline", stitch.RenderOptions{Format: "png", Quality: "high", CaptionMode: "burn", FrameTimeUS: frameUS})
	if err != nil {
		t.Fatal(err)
	}
	workerID := "frame-latency-baseline"
	claimed, err := dbc.Queries(ctx).FindAndLockPendingStitchJob(ctx, &workerID)
	if err != nil {
		t.Fatal(err)
	}
	if claimed.ID != job.ID {
		t.Fatalf("claimed %s, wanted %s", uuidString(claimed.ID), uuidString(job.ID))
	}
	var snapshot stitch.RenderSnapshot
	if err := json.Unmarshal(claimed.DocumentSnapshot, &snapshot); err != nil {
		t.Fatal(err)
	}
	directStarted := time.Now()
	directPNG, err := RenderCanonicalFrame(ctx, dbc.Queries(ctx), exports, downloads, snapshot, frameUS)
	if err != nil {
		t.Fatal(err)
	}
	directDuration := time.Since(directStarted)
	directImage, err := png.Decode(bytes.NewReader(directPNG))
	if err != nil {
		t.Fatal(err)
	}
	if directImage.Bounds().Dx() != 1920 || directImage.Bounds().Dy() != 1080 {
		t.Fatalf("direct canvas=%v, want 1920x1080", directImage.Bounds())
	}
	dr, dg, db, _ := directImage.At(120, 120).RGBA()
	if dr < 40000 || dg > 16000 || db > 16000 {
		t.Fatalf("direct overlay pixel=%d,%d,%d; want red", dr, dg, db)
	}
	fingerprint, err := stitch.CaptionFrameSourceFingerprint(ctx, dbc, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	cacheID, err := stitch.CacheCaptionFramePreviewForViewerWithFingerprint(owner.String(), project.String(), fingerprint, 0, snapshot, frameUS, directPNG)
	if err != nil {
		t.Fatal(err)
	}
	warmStarted := time.Now()
	warmID, hit := stitch.CaptionFramePreviewCacheIDWithFingerprint(owner.String(), project.String(), fingerprint, 0, snapshot, frameUS)
	warmPNG, available := stitch.GetCaptionFramePreview(warmID)
	warmDuration := time.Since(warmStarted)
	if !hit || !available || warmID != cacheID || len(warmPNG) != len(directPNG) {
		t.Fatalf("warm cache lookup hit=%v available=%v id=%q want=%q png=%d want=%d", hit, available, warmID, cacheID, len(warmPNG), len(directPNG))
	}

	started := time.Now()
	if err := processStitch(ctx, dbc.Queries(ctx), exports, downloads, claimed); err != nil {
		t.Fatal(err)
	}
	baseline := time.Since(started)
	got, err := store.GetRenderJob(ctx, owner, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "ready" || got.MIME != "image/png" {
		t.Fatalf("baseline frame job status=%q mime=%q error=%q", got.Status, got.MIME, got.Error)
	}
	info, err := os.Stat(got.FilePath)
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(got.FilePath)
	if err != nil {
		t.Fatal(err)
	}
	img, decodeErr := png.Decode(file)
	_ = file.Close()
	if decodeErr != nil {
		t.Fatal(decodeErr)
	}
	if img.Bounds().Dx() != 1920 || img.Bounds().Dy() != 1080 {
		t.Fatalf("baseline canvas=%v, want 1920x1080", img.Bounds())
	}
	r, g, b, _ := img.At(120, 120).RGBA()
	if r < 40000 || g > 16000 || b > 16000 {
		t.Fatalf("timed overlay pixel=%d,%d,%d; want red", r, g, b)
	}
	t.Logf("direct RenderCanonicalFrame: duration=%s png_bytes=%d source=1920x1080x90s target=%s", directDuration, len(directPNG), fmtUS(frameUS))
	t.Logf("warm caption preview cache lookup: duration=%s png_bytes=%d (no renderer call)", warmDuration, len(warmPNG))
	t.Logf("reference bounded worker baseline from pre-renderer run: duration=2.3915021s png_bytes=24763; current worker=%s/%d bytes", baseline, info.Size())
}

func fmtUS(us int64) string { return fmt.Sprintf("%.3fs", float64(us)/1e6) }
