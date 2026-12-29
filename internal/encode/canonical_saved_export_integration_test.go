//go:build integration

package encode

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestSavedDatabaseRevisionExportMatchesPreviewAfterLaterEdit(t *testing.T) {
	dsn := encodeIntegrationDatabaseDSN()
	if err := requireVerificationDSN(dsn); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ENCODE_INTEGRATION_DSN", dsn)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	ctx = runtimecfg.WithSnapshot(ctx, runtimecfg.Snapshot{"processing.export_threads": 1})
	dbc, pool := openEncodeIntegrationDB(t, ctx)
	owner := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	video := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := pool.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)`, owner, owner.String(), owner.String()+"@saved-export.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,duration_seconds) VALUES($1,$2,$3,'saved export source',2)`, video, "saved-export-"+video.String(), owner); err != nil {
		t.Fatal(err)
	}

	downloads, exports := t.TempDir(), t.TempDir()
	videoDir := filepath.Join(downloads, video.String())
	if err := os.MkdirAll(videoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sourcePath := filepath.Join(videoDir, video.String()+".video.mp4")
	ffmpeg := workerTool(t, "ffmpeg")
	runSavedExportTool(t, ffmpeg, "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i", "color=c=blue:s=320x180:r=24:d=2", "-filter_threads", "1", "-filter_complex_threads", "1", "-c:v", "libx264", "-threads", "1", "-preset", "ultrafast", "-pix_fmt", "yuv420p", sourcePath)

	store := stitch.NewStore(dbc)
	actor := stitch.Actor{Kind: "user", ID: owner.String(), Name: owner.String()}
	created, err := store.CreateTeaser(ctx, stitch.TeaserCreateInput{
		Owner: owner, OperationKey: uuid.NewString(), Title: "Saved export source", Width: 160, Height: 90,
		Segments: []stitch.Segment{{ID: "source", Type: "video", VideoID: video.String(), DurationUS: 2_000_000}}, Actor: actor,
	})
	if err != nil {
		t.Fatal(err)
	}
	project := created.Snapshot.ID
	red := stitch.Overlay{ID: "color-block", Kind: "rectangle", X: 0, Y: 0, Width: 80, Height: 90, Color: "#ff0000", Background: "#ff0000", Opacity: 1, StartUS: 0, EndUS: 1_000_000, Visible: true, Z: 1}
	saved, err := store.Commit(ctx, owner, project, created.Snapshot.Revision, uuid.NewString(), actor, "Save red overlay", []stitch.Operation{{Type: "upsert_overlay", Overlay: &red}})
	if err != nil {
		t.Fatal(err)
	}
	if saved.Snapshot.Revision <= created.Snapshot.Revision {
		t.Fatalf("saved edit did not advance revision: create=%d saved=%d", created.Snapshot.Revision, saved.Snapshot.Revision)
	}
	var persistedEdits int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM stitch_edits WHERE project_id=$1 AND revision=$2`, project, saved.Snapshot.Revision).Scan(&persistedEdits); err != nil || persistedEdits != 1 {
		t.Fatalf("saved revision missing from edit history: count=%d err=%v", persistedEdits, err)
	}

	options := stitch.RenderOptions{Format: "mp4", Quality: "high", CaptionMode: "none", Scope: "all"}
	queued, err := store.QueueExport(ctx, owner, project, saved.Snapshot.Revision, "saved-export-"+uuid.NewString(), options)
	if err != nil {
		t.Fatal(err)
	}
	var frozen stitch.RenderSnapshot
	if err := json.Unmarshal(queued.Document, &frozen); err != nil {
		t.Fatalf("decode queued frozen snapshot: %v", err)
	}
	if frozen.Document.Title != saved.Snapshot.Document.Title || len(frozen.Document.Overlays) != 1 || frozen.Document.Overlays[0].Color != "#ff0000" {
		t.Fatalf("queued export did not freeze saved revision %d: title=%q overlays=%+v", saved.Snapshot.Revision, frozen.Document.Title, frozen.Document.Overlays)
	}
	savedTimeline, err := stitch.ProjectTimeline(saved.Snapshot.Document, nil)
	if err != nil {
		t.Fatalf("resolve saved revision timeline: %v", err)
	}
	if frozen.Timeline.DurationUS != savedTimeline.DurationUS {
		t.Fatalf("queued timeline differs from saved revision: queued=%d saved=%d", frozen.Timeline.DurationUS, savedTimeline.DurationUS)
	}

	green := red
	green.Color, green.Background = "#00ff00", "#00ff00"
	later, err := store.Commit(ctx, owner, project, saved.Snapshot.Revision, uuid.NewString(), actor, "Change overlay after queue", []stitch.Operation{{Type: "upsert_overlay", Overlay: &green}})
	if err != nil {
		t.Fatal(err)
	}
	if later.Snapshot.Revision == saved.Snapshot.Revision || later.Snapshot.Document.Overlays[0].Color != "#00ff00" {
		t.Fatalf("later edit did not change current project: revision=%d overlay=%+v", later.Snapshot.Revision, later.Snapshot.Document.Overlays)
	}

	previewPNG, err := RenderCanonicalFrame(ctx, dbc.Queries(ctx), exports, downloads, frozen, 500_000)
	if err != nil {
		t.Fatalf("render saved snapshot preview: %v", err)
	}
	workerID := "saved-export-verify"
	claimed, err := dbc.Queries(ctx).FindAndLockPendingStitchJob(ctx, &workerID)
	if err != nil {
		t.Fatal(err)
	}
	if claimed.ID != queued.ID {
		t.Fatalf("claimed unexpected export %s, wanted %s", uuidString(claimed.ID), uuidString(queued.ID))
	}
	if err := processStitch(ctx, dbc.Queries(ctx), exports, downloads, claimed); err != nil {
		t.Fatalf("process queued export: %v", err)
	}
	result, err := store.GetRenderJob(ctx, owner, queued.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "ready" || result.FilePath == "" {
		t.Fatalf("queued export did not finish ready: status=%q path=%q error=%q", result.Status, result.FilePath, result.Error)
	}
	// All completed jobs record finalization. A post-render composition
	// records an additional finalize event before beginning the extra pass.
	var finalizeEvents int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM stitch_job_events WHERE job_id=$1 AND kind='stage' AND detail=$2`, queued.ID, ExportStageFinalize).Scan(&finalizeEvents); err != nil || finalizeEvents != 1 {
		t.Fatalf("expected only normal export finalization: events=%d err=%v", finalizeEvents, err)
	}
	probe := workerTool(t, "ffprobe")
	duration, err := strconv.ParseFloat(strings.TrimSpace(runSavedExportTool(t, probe, "-v", "error", "-show_entries", "format=duration", "-of", "default=nw=1:nk=1", result.FilePath)), 64)
	if err != nil || duration < 1.8 || duration > 2.2 {
		t.Fatalf("export duration=%0.3f err=%v", duration, err)
	}

	framePath := filepath.Join(t.TempDir(), "export-frame.png")
	runSavedExportTool(t, ffmpeg, "-hide_banner", "-loglevel", "error", "-y", "-ss", "0.5", "-i", result.FilePath, "-filter_threads", "1", "-filter_complex_threads", "1", "-threads", "1", "-frames:v", "1", framePath)
	previewImage, err := png.Decode(bytes.NewReader(previewPNG))
	if err != nil {
		t.Fatalf("decode direct preview: %v", err)
	}
	f, err := os.Open(framePath)
	if err != nil {
		t.Fatal(err)
	}
	exportImage, decodeErr := png.Decode(f)
	_ = f.Close()
	if decodeErr != nil {
		t.Fatalf("decode exported frame: %v", decodeErr)
	}
	if previewImage.Bounds().Dx() != 160 || previewImage.Bounds().Dy() != 90 || exportImage.Bounds().Dx() != 160 || exportImage.Bounds().Dy() != 90 {
		t.Fatalf("preview/export frame dimensions: preview=%v export=%v", previewImage.Bounds(), exportImage.Bounds())
	}
	pr, pg, pb, _ := previewImage.At(40, 45).RGBA()
	er, eg, eb, _ := exportImage.At(40, 45).RGBA()
	if pr < pg+20000 || pr < pb+20000 || er < eg+20000 || er < eb+20000 {
		t.Fatalf("worker output did not preserve queued red overlay after later green edit: preview=(%d,%d,%d) export=(%d,%d,%d)", pr, pg, pb, er, eg, eb)
	}
	if absDiff(int64(pr), int64(er)) > 16000 || absDiff(int64(pg), int64(eg)) > 16000 || absDiff(int64(pb), int64(eb)) > 16000 {
		t.Fatalf("preview/export colors diverged at overlay center: preview=(%d,%d,%d) export=(%d,%d,%d)", pr, pg, pb, er, eg, eb)
	}
	pr, pg, pb, _ = previewImage.At(120, 45).RGBA()
	er, eg, eb, _ = exportImage.At(120, 45).RGBA()
	if pb < pr+20000 || pb < pg+20000 || eb < er+20000 || eb < eg+20000 {
		t.Fatalf("later green edit or overlay geometry changed unedited source pixels: preview=(%d,%d,%d) export=(%d,%d,%d)", pr, pg, pb, er, eg, eb)
	}
	if absDiff(int64(pr), int64(er)) > 16000 || absDiff(int64(pg), int64(eg)) > 16000 || absDiff(int64(pb), int64(eb)) > 16000 {
		t.Fatalf("preview/export source pixels diverged: preview=(%d,%d,%d) export=(%d,%d,%d)", pr, pg, pb, er, eg, eb)
	}
	runSavedExportTool(t, ffmpeg, "-hide_banner", "-loglevel", "error", "-y", "-ss", "1.5", "-i", result.FilePath, "-threads", "1", "-frames:v", "1", framePath)
	lateBytes, err := os.ReadFile(framePath)
	if err != nil {
		t.Fatal(err)
	}
	lateFrame, err := png.Decode(bytes.NewReader(lateBytes))
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, _ := lateFrame.At(40, 45).RGBA()
	if b < r+20000 || b < g+20000 {
		t.Fatalf("overlay persisted past its end: pixel=(%d,%d,%d)", r, g, b)
	}
}

func requireVerificationDSN(dsn string) error {
	parsed, err := url.Parse(dsn)
	if err != nil || parsed == nil {
		return fmt.Errorf("invalid ENCODE_INTEGRATION_DSN")
	}
	host := parsed.Hostname()
	database := strings.TrimPrefix(parsed.Path, "/")
	username := ""
	if parsed.User != nil {
		username = parsed.User.Username()
	}
	loopback := host == "localhost" || host == "127.0.0.1" || host == "::1"
	bridgeTarget := loopback && parsed.Port() == "15439" && strings.HasPrefix(database, "rewind_verify_")
	containerTarget := host == "postgres" && parsed.Port() == "5432" && strings.HasPrefix(database, "rewind_verify_") && username == database
	if !bridgeTarget && !containerTarget {
		return fmt.Errorf("refusing integration database outside the dedicated scratch target")
	}
	return nil
}

func absDiff(a, b int64) int64 {
	if a > b {
		return a - b
	}
	return b - a
}

func runSavedExportTool(t *testing.T, path string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if strings.EqualFold(filepath.Base(path), "ffmpeg.exe") || strings.EqualFold(filepath.Base(path), "ffmpeg") {
		args = append([]string{"-threads", "1", "-filter_threads", "1", "-filter_complex_threads", "1"}, args...)
	}
	out, err := exec.CommandContext(ctx, path, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", filepath.Base(path), err, out)
	}
	return string(out)
}
