//go:build integration

package encode

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/stitch"
)

// TestCanonicalPreviewExportPixelParity compares direct frames and the live
// proxy with a database-backed worker export from the same frozen snapshot.
func TestCanonicalPreviewExportPixelParity(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ENCODE_INTEGRATION_DSN"))
	if err := requireVerificationDSN(dsn); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ENCODE_INTEGRATION_DSN", dsn)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	ctx = runtimecfg.WithSnapshot(ctx, runtimecfg.Snapshot{"processing.export_threads": 1})
	dbc, pool := openEncodeIntegrationDB(t, ctx)
	owner := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	project := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	video := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := pool.Exec(ctx, "INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)", owner, owner.String(), owner.String()+"@preview-parity-test"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title) VALUES($1,$2,$3,'preview parity fixture')", video, "preview-parity-"+video.String(), owner); err != nil {
		t.Fatal(err)
	}
	downloads, exports := t.TempDir(), t.TempDir()
	videoDir := filepath.Join(downloads, video.String())
	if err := os.MkdirAll(videoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(videoDir, video.String()+".video.mp4")
	ffmpeg := workerTool(t, "ffmpeg")
	workerRun(t, ffmpeg, "-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "color=c=red:s=320x180:r=24:d=2",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=2",
		"-filter_complex", "[0:v]drawbox=x=160:y=0:w=160:h=180:color=blue:t=fill[v]",
		"-map", "[v]", "-map", "1:a", "-shortest",
		"-filter_threads", "1", "-filter_complex_threads", "1", "-c:v", "libx264", "-threads", "1", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-c:a", "aac", input)

	doc := stitch.Document{
		Version: stitch.CurrentVersion, Title: "preview parity fixture", FPS: 24, Width: 90, Height: 160,
		Segments: []stitch.Segment{{ID: "source", Type: "video", VideoID: video.String(), StartUS: 0, SourceInUS: 0, DurationUS: 2_000_000,
			Layout: &stitch.TeaserLayout{Mode: stitch.TeaserLayoutSingleSpeaker, Fit: "cover", Crops: []stitch.TeaserCrop{{X: 0, Y: 0, Width: .5, Height: 1}}}, GainDB: -6}},
		Captions: []stitch.Caption{{ID: "caption", SegmentID: "source", Text: "PARITY TEST", StartUS: 500_000, EndUS: 1_750_000,
			Alignment: "valid", Words: []stitch.Word{{Text: "PARITY", StartUS: 500_000, EndUS: 1_000_000}, {Text: "TEST", StartUS: 1_000_000, EndUS: 1_500_000}},
			Style: stitch.CaptionStyle{Font: "Anton", FontSize: 28, Color: "#ffffff", Bold: true, OutlineColor: "#000000", OutlineWidth: 2,
				HighlightColor: "#00ff00", WordHighlight: true, PositionSet: true, X: 45, Y: 140}}},
		Overlays: []stitch.Overlay{
			{ID: "marker", Kind: "rectangle", X: 5, Y: 5, Width: 18, Height: 16, Color: "#00ff00", Background: "#00ff00", Opacity: .8,
				StartUS: 0, EndUS: 2_000_000, Visible: true, Z: 2},
			{ID: "overlay-text", Kind: "text", Text: "OVERLAY", X: 24, Y: 62, Width: 64, Height: 24, Color: "#ffffff", Font: "Anton", FontSize: 20, Opacity: 1,
				StartUS: 0, EndUS: 2_000_000, Visible: true, Z: 3},
		},
	}
	if err := stitch.Validate(doc); err != nil {
		t.Fatalf("invalid synthetic project: %v", err)
	}
	docJSON, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO stitch_projects(id,created_by,title,segments,global_filters,document,document_version,revision,editor_enabled) VALUES($1,$2,$3,'[]','[]',$4,$5,0,true)", project, owner, doc.Title, docJSON, stitch.CurrentVersion); err != nil {
		t.Fatal(err)
	}
	store := stitch.NewStore(dbc)
	workerID := "preview-parity-worker"
	fontFrames := map[string]image.Image{}
	overlayFontFrames := map[string]image.Image{}
	currentRevision := int64(0)
	currentFont := "Anton"
	for _, tc := range []struct {
		name         string
		mode         string
		font         string
		highlight    bool
		highlightSet bool
	}{
		{name: "burn-inherit", mode: "burn", font: "Anton"},
		{name: "burn-highlight-on", mode: "burn", font: "Anton", highlight: true, highlightSet: true},
		{name: "burn-highlight-off", mode: "burn", font: "Anton", highlightSet: true},
		{name: "burn-other-font", mode: "burn", font: "Oswald", highlight: true, highlightSet: true},
		{name: "captions-off", mode: "none"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.font != "" && tc.font != currentFont {
				caption := doc.Captions[0]
				caption.Style.Font = tc.font
				overlay := doc.Overlays[1]
				overlay.Font = tc.font
				committed, err := store.Commit(ctx, owner, project, currentRevision,
					"preview-parity-font-"+tc.font,
					stitch.Actor{Kind: "user", ID: owner.String(), Name: "preview parity fixture"},
					"Select caption and overlay fonts for parity fixture", []stitch.Operation{
						{Type: "upsert_caption", Caption: &caption},
						{Type: "upsert_overlay", Overlay: &overlay},
					})
				if err != nil {
					t.Fatalf("commit fixture font %s: %v", tc.font, err)
				}
				currentRevision, currentFont = committed.Revision, tc.font
			}
			opts := stitch.RenderOptions{Format: "mp4", Quality: "high", CaptionMode: tc.mode, Scope: "all",
				WordHighlight: tc.highlight, WordHighlightSet: tc.highlightSet}
			job, err := store.QueueExport(ctx, owner, project, currentRevision, "preview-parity-"+tc.name, opts)
			if err != nil {
				t.Fatal(err)
			}
			claimed, err := dbConnClaimStitchJob(ctx, dbc, workerID, job.ID)
			if err != nil {
				t.Fatal(err)
			}
			var snapshot stitch.RenderSnapshot
			if err := json.Unmarshal(claimed.DocumentSnapshot, &snapshot); err != nil {
				t.Fatal(err)
			}
			frame, err := RenderCanonicalFrame(ctx, dbc.Queries(ctx), exports, downloads, snapshot, 1_250_000)
			if err != nil {
				t.Fatalf("direct frame: %v", err)
			}
			frameImage, err := png.Decode(bytes.NewReader(frame))
			if err != nil {
				t.Fatalf("decode direct frame: %v", err)
			}
			if err := processStitch(ctx, dbc.Queries(ctx), exports, downloads, claimed); err != nil {
				t.Fatalf("worker export: %v", err)
			}
			ready, err := store.GetRenderJob(ctx, owner, job.ID)
			if err != nil || ready.Status != "ready" || ready.FilePath == "" {
				t.Fatalf("worker job status=%q path=%q err=%v", ready.Status, ready.FilePath, err)
			}
			exportPNG := parityFramePNGAt(t, ffmpeg, ready.FilePath, 1.25, 90, 160)
			exportImage, err := png.Decode(bytes.NewReader(exportPNG))
			if err != nil {
				t.Fatalf("decode export frame: %v", err)
			}
			if err := assertParityRegion(frameImage, exportImage, image.Rect(0, 0, 90, 160), 24); err != nil {
				savePreviewParityEvidence(t, tc.name, input, claimed.DocumentSnapshot, frame, ready.FilePath, exportPNG)
				t.Fatalf("frame/export parity: %v", err)
			}
			assertParityPixels(t, frameImage, image.Rect(4, 4, 24, 22), "green overlay")
			assertCaptionColor(t, frameImage, image.Rect(22, 56, 89, 86), "white")
			captionRegion := image.Rect(8, 110, 82, 155)
			if tc.mode == "burn" {
				if tc.highlightSet && tc.highlight {
					assertCaptionColor(t, frameImage, captionRegion, "green")
				} else if tc.highlightSet {
					assertCaptionColor(t, frameImage, captionRegion, "white")
				} else {
					assertCaptionColor(t, frameImage, captionRegion, "green")
				}
			} else {
				assertCaptionAbsent(t, frameImage, captionRegion)
			}
			if tc.name == "burn-highlight-on" || tc.name == "burn-other-font" {
				fontFrames[tc.font] = frameImage
				overlayFontFrames[tc.font] = frameImage
			}

			if tc.name == "burn-highlight-on" {
				offSnapshot := snapshot
				offSnapshot.Document.Overlays = nil
				offFrame, err := RenderCanonicalFrame(ctx, dbc.Queries(ctx), exports, downloads, offSnapshot, 1_250_000)
				if err != nil {
					t.Fatalf("render overlay-off frame: %v", err)
				}
				offImage, err := png.Decode(bytes.NewReader(offFrame))
				if err != nil {
					t.Fatalf("decode overlay-off frame: %v", err)
				}
				assertParityPixels(t, offImage, image.Rect(6, 6, 22, 20), "red source")

				proxySnapshot := snapshot
				proxy, err := RenderCanonicalProxy(ctx, dbc.Queries(ctx), exports, downloads, proxySnapshot, 1_250_000, 4_000_000)
				if err != nil {
					t.Fatalf("direct proxy: %v", err)
				}
				proxyPath := filepath.Join(t.TempDir(), "proxy.mp4")
				if err := os.WriteFile(proxyPath, proxy, 0o600); err != nil {
					t.Fatal(err)
				}
				proxyDuration, err := strconv.ParseFloat(strings.TrimSpace(workerRun(t, workerTool(t, "ffprobe"), "-v", "error", "-show_entries", "format=duration", "-of", "default=nw=1:nk=1", proxyPath)), 64)
				if err != nil || proxyDuration < 1.9 || proxyDuration > 2.1 {
					t.Fatalf("proxy duration=%0.3f err=%v, want the full 2-second fixture", proxyDuration, err)
				}
				proxyImage := parityFrameAt(t, ffmpeg, proxyPath, 1.25, 90, 160)
				if err := assertParityRegion(frameImage, proxyImage, image.Rect(0, 0, 90, 160), 30); err != nil {
					t.Fatalf("frame/proxy parity: %v", err)
				}
			}
		})
	}
	assertFontPixelsDiffer(t, fontFrames["Anton"], fontFrames["Oswald"], image.Rect(8, 110, 82, 155))
	assertFontPixelsDiffer(t, overlayFontFrames["Anton"], overlayFontFrames["Oswald"], image.Rect(22, 56, 89, 86))
}

func dbConnClaimStitchJob(ctx context.Context, dbc *db.DatabaseConnection, workerID string, want pgtype.UUID) (*db.FindAndLockPendingStitchJobRow, error) {
	claimed, err := dbc.Queries(ctx).FindAndLockPendingStitchJob(ctx, &workerID)
	if err != nil {
		return nil, err
	}
	if claimed.ID != want {
		return nil, fmt.Errorf("claimed stitch job %s, wanted %s", uuidString(claimed.ID), uuidString(want))
	}
	return claimed, nil
}

func parityFrameAt(t *testing.T, ffmpeg, input string, at float64, width, height int) image.Image {
	t.Helper()
	data := parityFramePNGAt(t, ffmpeg, input, at, width, height)
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func parityFramePNGAt(t *testing.T, ffmpeg, input string, at float64, width, height int) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "frame.png")
	workerRun(t, ffmpeg, "-hide_banner", "-loglevel", "error", "-y", "-ss", fmt.Sprintf("%.3f", at), "-i", input,
		"-vf", fmt.Sprintf("scale=%d:%d:flags=bilinear", width, height), "-frames:v", "1", path)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func savePreviewParityEvidence(t *testing.T, label, source string, snapshot, frame []byte, export string, exportFrame []byte) {
	t.Helper()
	dir := filepath.Join(".codex-tmp", "stitch-db-verify", "preview-parity-evidence")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Errorf("create parity evidence directory: %v", err)
		return
	}
	for name, data := range map[string][]byte{
		label + "-source.mp4":       mustReadEvidence(t, source),
		label + "-snapshot.json":    snapshot,
		label + "-frame.png":        frame,
		label + "-export-frame.png": exportFrame,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Errorf("save parity evidence %s: %v", name, err)
		}
	}
	if err := copyPreviewEvidence(export, filepath.Join(dir, label+"-export.mp4")); err != nil {
		t.Errorf("save parity export evidence: %v", err)
	}
}

func mustReadEvidence(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Errorf("read parity evidence %s: %v", path, err)
	}
	return data
}

func copyPreviewEvidence(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := in.WriteTo(out); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func assertParityRegion(a, b image.Image, region image.Rectangle, maxMeanDelta uint64) error {
	if a.Bounds().Dx() != b.Bounds().Dx() || a.Bounds().Dy() != b.Bounds().Dy() {
		return fmt.Errorf("frame size %v differs from export size %v", a.Bounds(), b.Bounds())
	}
	var delta uint64
	pixels := uint64(region.Dx() * region.Dy() * 3)
	for y := region.Min.Y; y < region.Max.Y; y++ {
		for x := region.Min.X; x < region.Max.X; x++ {
			ar, ag, ab, _ := a.At(x, y).RGBA()
			br, bg, bb, _ := b.At(x, y).RGBA()
			delta += parityAbsDelta(ar, br) + parityAbsDelta(ag, bg) + parityAbsDelta(ab, bb)
		}
	}
	mean := delta / pixels
	if mean > maxMeanDelta*257 {
		return fmt.Errorf("mean frame/export pixel delta=%d (8-bit), limit=%d", mean/257, maxMeanDelta)
	}
	return nil
}

func parityAbsDelta(a, b uint32) uint64 {
	if a > b {
		return uint64(a - b)
	}
	return uint64(b - a)
}

func assertParityPixels(t *testing.T, img image.Image, region image.Rectangle, want string) {
	t.Helper()
	seen := false
	for y := region.Min.Y; y < region.Max.Y && !seen; y++ {
		for x := region.Min.X; x < region.Max.X; x++ {
			r, g, b, _ := img.At(x, y).RGBA()
			if want == "green overlay" && g > r+16000 && g > b+16000 {
				seen = true
				break
			}
			if want == "red source" && r > g+16000 && r > b+16000 {
				seen = true
				break
			}
		}
	}
	if !seen {
		t.Fatalf("%s produced no visible pixels in %v", want, region)
	}
}

func assertCaptionColor(t *testing.T, img image.Image, region image.Rectangle, colorName string) {
	t.Helper()
	count := 0
	for y := region.Min.Y; y < region.Max.Y; y++ {
		for x := region.Min.X; x < region.Max.X; x++ {
			r, g, b, _ := img.At(x, y).RGBA()
			if colorName == "green" && g > r+14000 && g > b+14000 {
				count++
			}
			if colorName == "white" && r > 40000 && g > 40000 && b > 40000 {
				count++
			}
		}
	}
	if count < 8 {
		t.Fatalf("expected visible %s caption pixels, got %d in %v", colorName, count, region)
	}
}

func assertCaptionAbsent(t *testing.T, img image.Image, region image.Rectangle) {
	t.Helper()
	for y := region.Min.Y; y < region.Max.Y; y++ {
		for x := region.Min.X; x < region.Max.X; x++ {
			r, g, b, _ := img.At(x, y).RGBA()
			if r > 40000 && g > 40000 && b > 40000 {
				t.Fatalf("caption pixels visible at (%d,%d) with captions off", x, y)
			}
		}
	}
}

func assertFontPixelsDiffer(t *testing.T, a, b image.Image, region image.Rectangle) {
	t.Helper()
	if a == nil || b == nil {
		t.Fatal("caption font fixture frames were not captured")
	}
	differing := 0
	for y := region.Min.Y; y < region.Max.Y; y++ {
		for x := region.Min.X; x < region.Max.X; x++ {
			ar, ag, ab, _ := a.At(x, y).RGBA()
			br, bg, bb, _ := b.At(x, y).RGBA()
			if parityAbsDelta(ar, br)+parityAbsDelta(ag, bg)+parityAbsDelta(ab, bb) > 6000 {
				differing++
			}
		}
	}
	if differing < 12 {
		t.Fatalf("Anton and Oswald caption renders differ at only %d pixels", differing)
	}
}
