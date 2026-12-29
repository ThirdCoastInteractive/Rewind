//go:build integration

package encode

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/exportq"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/censor"
)

const encodeIntegrationDSN = "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable"

func encodeIntegrationDatabaseDSN() string {
	if value := strings.TrimSpace(os.Getenv("ENCODE_INTEGRATION_DSN")); value != "" {
		return value
	}
	return encodeIntegrationDSN
}

func openEncodeIntegrationDB(t *testing.T, ctx context.Context) (*db.DatabaseConnection, *pgxpool.Pool) {
	t.Helper()
	dsn := encodeIntegrationDatabaseDSN()
	adminCfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := pgxpool.NewWithConfig(ctx, adminCfg)
	if err != nil {
		t.Fatal(err)
	}
	schema := "encode_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.Exec(ctx, `CREATE SCHEMA "`+schema+`"`); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		_, _ = admin.Exec(ctx, `DROP SCHEMA "`+schema+`" CASCADE`)
		admin.Close()
		t.Fatal(err)
	}
	cfg.MaxConns = 2
	var extensions string
	if err := admin.QueryRow(ctx, `SELECT COALESCE(string_agg(DISTINCT quote_ident(n.nspname), ','), '') FROM pg_extension e JOIN pg_namespace n ON n.oid=e.extnamespace`).Scan(&extensions); err != nil {
		_, _ = admin.Exec(ctx, `DROP SCHEMA "`+schema+`" CASCADE`)
		admin.Close()
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + "," + strings.Trim(extensions, ",") + ",public"
	cfg.AfterConnect = func(_ context.Context, conn *pgx.Conn) error {
		conn.TypeMap().RegisterType(&pgtype.Type{Name: "tsvector", OID: 3614, Codec: &pgtype.TextCodec{}})
		return nil
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		_, _ = admin.Exec(ctx, `DROP SCHEMA "`+schema+`" CASCADE`)
		admin.Close()
		t.Fatal(err)
	}
	goose.SetTableName(schema + ".goose_db_version")
	dbc := &db.DatabaseConnection{Pool: pool}
	err = dbc.Migrate(ctx)
	goose.SetTableName("goose_db_version")
	if err != nil {
		pool.Close()
		_, _ = admin.Exec(ctx, `DROP SCHEMA "`+schema+`" CASCADE`)
		admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		_, _ = admin.Exec(context.Background(), `DROP SCHEMA "`+schema+`" CASCADE`)
		admin.Close()
	})
	return dbc, pool
}

func TestCanonicalWorkerDisposableQueueAndFrame(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	d, p := openEncodeIntegrationDB(t, ctx)
	owner := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	project := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	video := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := p.Exec(ctx, "INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)", owner, owner.String(), owner.String()+"@worker-test"); err != nil {
		p.Close()
		t.Fatal(err)
	}
	if _, err := p.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title) VALUES($1,$2,$3,'worker fixture')", video, "worker-fixture-"+video.String(), owner); err != nil {
		t.Fatal(err)
	}
	downloads, exports := t.TempDir(), t.TempDir()
	videoDir := filepath.Join(downloads, video.String())
	if err := os.MkdirAll(videoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(videoDir, video.String()+".video.mp4")
	ffmpeg := workerTool(t, "ffmpeg")
	workerRun(t, ffmpeg, "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i", "color=c=black:s=320x180:r=24:d=4", "-c:v", "libx264", "-pix_fmt", "yuv420p", input)
	workerProbe := workerTool(t, "ffprobe")
	t.Logf("source streams: %s", workerRun(t, workerProbe, "-v", "error", "-show_entries", "stream=codec_type,width,height", "-of", "json", input))
	doc := stitch.Document{Version: stitch.CurrentVersion, Title: "worker fixture", FPS: 24, Width: 160, Height: 90, Segments: []stitch.Segment{{ID: "video", Type: "video", VideoID: video.String(), StartUS: 0, SourceInUS: 0, DurationUS: 4_000_000}}, Overlays: []stitch.Overlay{{ID: "box", Kind: "rectangle", X: 10, Y: 10, Width: 20, Height: 20, Color: "#ff0000", Background: "#ff0000", Opacity: 1, StartUS: 0, EndUS: 4_000_000, Visible: true, Z: 1}}}
	docJSON, _ := json.Marshal(doc)
	if _, err := p.Exec(ctx, "INSERT INTO stitch_projects(id,created_by,title,segments,global_filters,document,document_version,revision,editor_enabled) VALUES($1,$2,$3,'[]','[]',$4,$5,0,true)", project, owner, doc.Title, docJSON, stitch.CurrentVersion); err != nil {
		t.Fatal(err)
	}
	// Clear only this fixture owner's stale queue so parallel disposable fixtures
	// cannot interfere with one another.
	if _, err := p.Exec(ctx, "DELETE FROM stitch_jobs WHERE created_by=$1 AND status='queued'", owner); err != nil {
		t.Fatal(err)
	}
	store := stitch.NewStore(d)
	opts := stitch.RenderOptions{Format: "mp4", Quality: "high", CaptionMode: "none", Scope: "range", StartUS: 1_000_000, EndUS: 2_500_000}
	job, err := store.QueueExport(ctx, owner, project, 0, "worker-export", opts)
	if err != nil {
		t.Fatal(err)
	}
	workerID := "worker-test"
	claimed, err := d.Queries(ctx).FindAndLockPendingStitchJob(ctx, &workerID)
	if err != nil {
		t.Fatal(err)
	}
	if claimed.ID != job.ID {
		t.Fatalf("claimed unexpected job %s (wanted %s)", uuidString(claimed.ID), uuidString(job.ID))
	}
	probe := workerTool(t, "ffprobe")
	if err := processStitch(ctx, d.Queries(ctx), exports, downloads, claimed); err != nil {
		t.Fatal(err)
	}
	preProbe := workerRun(t, probe, "-v", "error", "-show_entries", "stream=codec_type", "-of", "csv=p=0", filepath.Join(exports, "stitch", uuidString(job.ID)+".mp4"))
	t.Logf("post-worker streams: %s", preProbe)
	got, err := store.GetRenderJob(ctx, owner, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "ready" || got.MIME != "video/mp4" || got.FilePath == "" {
		t.Fatalf("job=%+v", got)
	}
	if got.Progress != 100 {
		t.Fatalf("progress=%d", got.Progress)
	}
	raw := workerRun(t, probe, "-v", "error", "-select_streams", "v:0", "-show_entries", "stream=width,height", "-of", "json", got.FilePath)
	duration := workerRun(t, probe, "-v", "error", "-show_entries", "format=duration", "-of", "default=nw=1:nk=1", got.FilePath)
	if !strings.Contains(raw, "160") || !strings.Contains(raw, "90") || !strings.Contains(duration, "1.") {
		t.Fatalf("probe=%s", raw)
	}
	var posterSnapshot stitch.RenderSnapshot
	if err := json.Unmarshal(got.Document, &posterSnapshot); err != nil {
		t.Fatal(err)
	}
	var frameJobsBefore int
	if err := p.QueryRow(ctx, `SELECT count(*) FROM stitch_jobs WHERE project_id=$1 AND render_kind='frame'`, project).Scan(&frameJobsBefore); err != nil {
		t.Fatal(err)
	}
	posterPNG, err := RenderExportPoster(ctx, d.Queries(ctx), exports, downloads, posterSnapshot)
	if err != nil || len(posterPNG) == 0 {
		t.Fatalf("synchronous export poster bytes=%d err=%v", len(posterPNG), err)
	}
	var frameJobsAfter int
	if err := p.QueryRow(ctx, `SELECT count(*) FROM stitch_jobs WHERE project_id=$1 AND render_kind='frame'`, project).Scan(&frameJobsAfter); err != nil || frameJobsAfter != frameJobsBefore {
		t.Fatalf("poster rendering enqueued frame jobs: %d -> %d err=%v", frameJobsBefore, frameJobsAfter, err)
	}
	frame, err := store.QueueFrame(ctx, owner, project, 0, "worker-frame", stitch.RenderOptions{Format: "mp4", Quality: "high", CaptionMode: "none", FrameTimeUS: 1_000_000})
	if err != nil {
		t.Fatal(err)
	}
	workerID = "worker-frame"
	claimed, err = d.Queries(ctx).FindAndLockPendingStitchJob(ctx, &workerID)
	if err != nil {
		t.Fatal(err)
	}
	if err := processStitch(ctx, d.Queries(ctx), exports, downloads, claimed); err != nil {
		t.Fatal(err)
	}
	frameJob, err := store.GetRenderJob(ctx, owner, frame.ID)
	if err != nil {
		t.Fatal(err)
	}
	if frameJob.Status != "ready" || frameJob.MIME != "image/png" || !strings.HasSuffix(frameJob.FilePath, ".png") {
		t.Fatalf("frame=%+v", frameJob)
	}
	f, err := os.Open(frameJob.FilePath)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(f)
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, _ := img.At(15, 15).RGBA()
	if r < 40000 || g > 12000 || b > 12000 {
		t.Fatalf("frame rectangle pixel=%d,%d,%d", r, g, b)
	}
}

func TestDirectProxyStreamsCaptionOverlayAndCensorWithoutFiles(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	d, p := openEncodeIntegrationDB(t, ctx)
	owner, project, video := pgtype.UUID{Bytes: uuid.New(), Valid: true}, pgtype.UUID{Bytes: uuid.New(), Valid: true}, pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := p.Exec(ctx, "INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)", owner, owner.String(), owner.String()+"@proxy-test"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title) VALUES($1,$2,$3,'proxy fixture')", video, "proxy-fixture-"+video.String(), owner); err != nil {
		t.Fatal(err)
	}
	downloads, exports := t.TempDir(), t.TempDir()
	videoDir := filepath.Join(downloads, video.String())
	if err := os.MkdirAll(videoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(videoDir, video.String()+".video.mp4")
	workerRun(t, workerTool(t, "ffmpeg"), "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "color=c=0x204060:s=1920x1080:r=24:d=4", "-f", "lavfi", "-i", "sine=frequency=440:duration=4", "-shortest", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-c:a", "aac", input)
	doc := stitch.Document{Version: stitch.CurrentVersion, Title: "direct proxy fixture", FPS: 24, Width: 1920, Height: 1080, Segments: []stitch.Segment{{ID: "source", Type: "video", VideoID: video.String(), StartUS: 0, SourceInUS: 0, DurationUS: 4_000_000}}, Captions: []stitch.Caption{{ID: "caption", SegmentID: "source", Text: "DIRECT PROXY", StartUS: 500_000, EndUS: 3_500_000, Alignment: "valid", Style: stitch.CaptionStyle{Font: "Tomorrow", FontSize: 48, Color: "#ffffff", X: 960, Y: 900}, Words: []stitch.Word{{Text: "DIRECT", StartUS: 500_000, EndUS: 1_000_000}, {Text: "PROXY", StartUS: 1_000_000, EndUS: 1_500_000}}}}, Overlays: []stitch.Overlay{{ID: "marker", Kind: "rectangle", X: 90, Y: 90, Width: 150, Height: 120, Color: "#ff0000", Background: "#ff0000", Opacity: 1, StartUS: 0, EndUS: 4_000_000, Visible: true, Z: 1}}}
	if err := stitch.Validate(doc); err != nil {
		t.Fatal(err)
	}
	jsonDoc, _ := json.Marshal(doc)
	if _, err := p.Exec(ctx, "INSERT INTO stitch_projects(id,created_by,title,segments,global_filters,document,document_version,revision,editor_enabled) VALUES($1,$2,$3,'[]','[]',$4,$5,0,true)", project, owner, doc.Title, jsonDoc, stitch.CurrentVersion); err != nil {
		t.Fatal(err)
	}
	store := stitch.NewStore(d)
	var jobsBefore int64
	if err := p.QueryRow(ctx, "SELECT COUNT(*) FROM stitch_jobs WHERE project_id=$1", project).Scan(&jobsBefore); err != nil {
		t.Fatal(err)
	}
	disabled := censor.Options{Enabled: false}
	snapshot, err := store.FrameSnapshot(ctx, owner, project, 0, stitch.ProxyRenderOptions(2_000_000, "burn", false, &disabled))
	if err != nil {
		t.Fatal(err)
	}
	// Exercise the same resolved interval shape as the project timeline; no transcript fallback is used.
	snapshot.Options.Censor = &censor.Options{Enabled: true, Mode: "tone", Mask: "asterisks", ToneHz: 1000}
	snapshot.Timeline.CensorIntervals = []stitch.TimelineCensorInterval{{ID: "censored", SegmentID: "source", VideoID: video.String(), Word: "DIRECT", WordStartUS: 500_000, WordEndUS: 1_000_000, StartUS: 500_000, EndUS: 1_000_000}}
	tmp := t.TempDir()
	home := t.TempDir()
	audioDir := t.TempDir()
	if len(snapshot.Fonts) == 0 {
		t.Fatal("caption fixture did not snapshot its installed font")
	}
	// A second valid font in a separate read-only directory guards the common
	// case where caption and title families resolve from different installs.
	fontData, err := os.ReadFile(snapshot.Fonts[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	secondFontDir := filepath.Join(home, "extra-fonts")
	if err := os.MkdirAll(secondFontDir, 0o755); err != nil {
		t.Fatal(err)
	}
	secondFontPath := filepath.Join(secondFontDir, "extra-caption-font.ttf")
	if err := os.WriteFile(secondFontPath, fontData, 0o444); err != nil {
		t.Fatal(err)
	}
	secondFontHash := sha256.Sum256(fontData)
	snapshot.Fonts = append(snapshot.Fonts, stitch.FontReference{Family: snapshot.Fonts[0].Family, Hash: hex.EncodeToString(secondFontHash[:]), Path: secondFontPath, Data: fontData})
	workerRun(t, workerTool(t, "ffmpeg"), "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "sine=frequency=880:duration=0.7", "-c:a", "pcm_s16le", filepath.Join(audioDir, "preview-beep.wav"))
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TMP", tmp)
	t.Setenv("TEMP", tmp)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
	t.Setenv("AUDIO_DIR", audioDir)
	before := proxyTreeManifest(t, downloads, exports, tmp, home, audioDir)
	frameSnapshot := snapshot
	frameSnapshot.Options.Censor = nil
	frame, err := RenderCanonicalFrame(ctx, d.Queries(ctx), exports, downloads, frameSnapshot, 1_500_000)
	if err != nil {
		t.Fatal(err)
	}
	if len(frame) < 8 || string(frame[:8]) != "\x89PNG\r\n\x1a\n" {
		t.Fatal("direct frame returned invalid PNG")
	}
	frameImage, err := png.Decode(bytes.NewReader(frame))
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, _ := frameImage.At(120, 120).RGBA()
	if r < 40000 || g > 16000 || b > 16000 {
		t.Fatalf("direct frame overlay pixel=%d,%d,%d", r, g, b)
	}
	proxy, err := RenderCanonicalProxy(ctx, d.Queries(ctx), exports, downloads, snapshot, 2_000_000, 4_000_000)
	if err != nil {
		t.Fatal(err)
	}
	if len(proxy) < 12 || !bytes.Contains(proxy[:min(len(proxy), 64)], []byte("ftyp")) {
		t.Fatal("direct proxy returned invalid MP4")
	}
	probe := exec.CommandContext(ctx, workerTool(t, "ffprobe"), "-v", "error", "-show_entries", "stream=codec_type,width,height", "-show_entries", "format=duration", "-of", "json", "pipe:0")
	probe.Stdin = bytes.NewReader(proxy)
	probeBytes, err := probe.Output()
	if err != nil {
		t.Fatalf("ffprobe direct proxy: %v", err)
	}
	var metadata struct {
		Streams []struct {
			CodecType string `json:"codec_type"`
			Width     int    `json:"width"`
			Height    int    `json:"height"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err = json.Unmarshal(probeBytes, &metadata); err != nil {
		t.Fatal(err)
	}
	videoOK, audioOK := false, false
	for _, s := range metadata.Streams {
		if s.CodecType == "video" && s.Width == 640 && s.Height == 360 {
			videoOK = true
		}
		if s.CodecType == "audio" {
			audioOK = true
		}
	}
	duration, err := strconv.ParseFloat(metadata.Format.Duration, 64)
	if err != nil || !videoOK || !audioOK || duration < 3.8 || duration > 4.2 {
		t.Fatalf("proxy metadata video=%v audio=%v duration=%v err=%v json=%s", videoOK, audioOK, duration, err, probeBytes)
	}
	decoded, err := runFFmpegOutput(ctx, []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-i", "pipe:0", "-frames:v", "1", "-pix_fmt", "rgb24", "-f", "rawvideo", "pipe:1"}, bytes.NewReader(proxy), nil, 640*360*3)
	if err != nil {
		t.Fatal(err)
	}
	px := (40*640 + 40) * 3
	if len(decoded) < px+3 || decoded[px] < 150 || decoded[px+1] > 100 || decoded[px+2] > 100 {
		t.Fatalf("proxy overlay pixel=%v", decoded[px:min(len(decoded), px+3)])
	}
	pcm, err := runFFmpegOutput(ctx, []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-i", "pipe:0", "-vn", "-ac", "1", "-ar", "48000", "-f", "f32le", "pipe:1"}, bytes.NewReader(proxy), nil, 2<<20)
	if err != nil {
		t.Fatal(err)
	}
	in440, in1000 := proxyToneEnergy(pcm, 0.65, 0.85)
	out440, out1000 := proxyToneEnergy(pcm, 2.0, 2.2)
	if in1000 < in440*4 || out440 < out1000*4 {
		t.Fatalf("censor audio did not switch tone/source frequencies: inside=(%.3f,%.3f) outside=(%.3f,%.3f)", in440, in1000, out440, out1000)
	}
	clipSnapshot := snapshot
	clipSnapshot.Options.Censor = &censor.Options{Enabled: true, Mode: "clip", Clip: "preview-beep", PadMS: 0, Mask: "asterisks"}
	clipProxy, err := RenderCanonicalProxy(ctx, d.Queries(ctx), exports, downloads, clipSnapshot, 2_000_000, 4_000_000)
	if err != nil {
		t.Fatal(err)
	}
	clipPCM, err := runFFmpegOutput(ctx, []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-i", "pipe:0", "-vn", "-ac", "1", "-ar", "48000", "-f", "f32le", "pipe:1"}, bytes.NewReader(clipProxy), nil, 2<<20)
	if err != nil {
		t.Fatal(err)
	}
	in440Clip := proxyFrequencyEnergy(clipPCM, 0.65, 0.85, 440)
	in880Clip := proxyFrequencyEnergy(clipPCM, 0.65, 0.85, 880)
	out440Clip := proxyFrequencyEnergy(clipPCM, 2.0, 2.2, 440)
	out880Clip := proxyFrequencyEnergy(clipPCM, 2.0, 2.2, 880)
	if in880Clip < in440Clip*4 || out440Clip < out880Clip*4 {
		t.Fatalf("clip censor audio did not replace only the interval: inside=(%.3f,%.3f) outside=(%.3f,%.3f)", in440Clip, in880Clip, out440Clip, out880Clip)
	}
	if after := proxyTreeManifest(t, downloads, exports, tmp, home, audioDir); !reflect.DeepEqual(before, after) {
		t.Fatalf("direct frame/proxy created or changed files: before=%v after=%v", before, after)
	}
	var jobsAfter int64
	if err := p.QueryRow(ctx, "SELECT COUNT(*) FROM stitch_jobs WHERE project_id=$1", project).Scan(&jobsAfter); err != nil {
		t.Fatal(err)
	}
	if jobsAfter != jobsBefore {
		t.Fatalf("direct frame/proxy changed stitch job count: before=%d after=%d", jobsBefore, jobsAfter)
	}
}

func proxyToneEnergy(pcm []byte, start, end float64) (float64, float64) {
	return proxyFrequencyEnergy(pcm, start, end, 440), proxyFrequencyEnergy(pcm, start, end, 1000)
}

func proxyFrequencyEnergy(pcm []byte, start, end, frequency float64) float64 {
	const rate = 48000
	first, last := int(start*rate), int(end*rate)
	var real, imag float64
	for i := first; i < last; i++ {
		off := i * 4
		if off+4 > len(pcm) {
			break
		}
		sample := float64(math.Float32frombits(binary.LittleEndian.Uint32(pcm[off : off+4])))
		tm := float64(i) / rate
		a := 2 * math.Pi * frequency * tm
		real += sample * math.Cos(a)
		imag += sample * math.Sin(a)
	}
	return real*real + imag*imag
}

func proxyTreeManifest(t *testing.T, roots ...string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, root := range roots {
		if err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			info, e := d.Info()
			if e != nil {
				return e
			}
			out[path] = fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano())
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func TestWorkerCancellationAcknowledgesAndRetries(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	dbc, p := openEncodeIntegrationDB(t, ctx)
	owner, project, video := pgtype.UUID{Bytes: uuid.New(), Valid: true}, pgtype.UUID{Bytes: uuid.New(), Valid: true}, pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := p.Exec(ctx, "INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)", owner, owner.String(), owner.String()+"@cancel-test"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title) VALUES($1,$2,$3,'cancel fixture')", video, "cancel-fixture-"+video.String(), owner); err != nil {
		p.Close()
		t.Fatal(err)
	}
	downloads, exports := t.TempDir(), t.TempDir()
	videoDir := filepath.Join(downloads, video.String())
	if err := os.MkdirAll(videoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(videoDir, video.String()+".video.mp4")
	ffmpeg := workerTool(t, "ffmpeg")
	workerRun(t, ffmpeg, "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i", "color=c=black:s=320x180:r=24:d=4", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", input)
	segments := make([]stitch.Segment, 24)
	for i := range segments {
		segments[i] = stitch.Segment{ID: fmt.Sprintf("clip-%02d", i), Type: "video", VideoID: video.String(), StartUS: int64(i) * 4_000_000, SourceInUS: 0, DurationUS: 4_000_000}
	}
	doc := stitch.Document{Version: stitch.CurrentVersion, Title: "cancel fixture", FPS: 24, Width: 320, Height: 180, Segments: segments}
	docJSON, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Exec(ctx, "INSERT INTO stitch_projects(id,created_by,title,segments,global_filters,document,document_version,revision,editor_enabled) VALUES($1,$2,$3,'[]','[]',$4,$5,0,true)", project, owner, doc.Title, docJSON, stitch.CurrentVersion); err != nil {
		t.Fatal(err)
	}
	store := stitch.NewStore(dbc)
	job, err := store.QueueExport(ctx, owner, project, 0, "cancel-worker", stitch.RenderOptions{Format: "mp4", Quality: "high", CaptionMode: "none", Scope: "range", StartUS: 0, EndUS: int64(len(segments)) * 4_000_000})
	if err != nil {
		t.Fatal(err)
	}
	workerCtx, stopWorker := context.WithCancel(ctx)
	wake := make(chan struct{}, 1)
	wake <- struct{}{}
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		stitchWorker(workerCtx, dbc, exports, downloads, "cancel-worker", wake, 0)
	}()
	deadline := time.Now().Add(10 * time.Second)
	var pid *int32
	for time.Now().Before(deadline) {
		if err := p.QueryRow(ctx, "SELECT pid FROM stitch_jobs WHERE id=$1", job.ID).Scan(&pid); err == nil && pid != nil {
			break
		}
		select {
		case <-workerDone:
			t.Fatal("worker exited before cancellation")
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pid == nil {
		t.Fatal("worker ffmpeg pid was not published")
	}
	queue := exportq.New(p, nil)
	actor := exportq.Actor{Kind: "human", ID: owner.String(), UserID: owner.String()}
	ackDeadline := time.Now().Add(5 * time.Second)
	if _, err := queue.Cancel(ctx, actor, exportq.IDsRequest{IDs: []string{job.ID.String()}}); err != nil {
		t.Fatal(err)
	}
	var status string
	var gotPID *int32
	var lockedAt *time.Time
	var lockedBy *string
	var finishedAt *time.Time
	for time.Now().Before(ackDeadline) {
		if err := p.QueryRow(ctx, "SELECT status::text,pid,locked_at,locked_by,finished_at FROM stitch_jobs WHERE id=$1", job.ID).Scan(&status, &gotPID, &lockedAt, &lockedBy, &finishedAt); err != nil {
			t.Fatal(err)
		}
		if status == "cancelled" && gotPID == nil && lockedAt == nil && lockedBy == nil && finishedAt != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if status != "cancelled" || gotPID != nil || lockedAt != nil || lockedBy != nil || finishedAt == nil {
		t.Fatalf("cancel acknowledgement status=%s pid=%v lock=%v/%v finished=%v", status, gotPID, lockedAt, lockedBy, finishedAt)
	}
	if _, err := os.Stat(filepath.Join(exports, "stitch", job.ID.String()+".mp4")); !os.IsNotExist(err) {
		t.Fatalf("partial output remains, stat err=%v", err)
	}
	if _, err := queue.Retry(ctx, actor, exportq.IDsRequest{IDs: []string{job.ID.String()}}); err != nil {
		t.Fatalf("retry after ack: %v", err)
	}
	select {
	case wake <- struct{}{}:
	default:
	}
	var attempts int
	claimDeadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(claimDeadline) {
		if err := p.QueryRow(ctx, "SELECT status::text,attempts FROM stitch_jobs WHERE id=$1", job.ID).Scan(&status, &attempts); err != nil {
			t.Fatal(err)
		}
		if status == "processing" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if status != "processing" || attempts != 2 {
		stopWorker()
		t.Fatalf("retried job was not claimed once: status=%s attempts=%d", status, attempts)
	}
	ackDeadline = time.Now().Add(5 * time.Second)
	if _, err := queue.Cancel(ctx, actor, exportq.IDsRequest{IDs: []string{job.ID.String()}}); err != nil {
		stopWorker()
		t.Fatal(err)
	}
	for time.Now().Before(ackDeadline) {
		if err := p.QueryRow(ctx, "SELECT status::text,pid,locked_at,locked_by,finished_at FROM stitch_jobs WHERE id=$1", job.ID).Scan(&status, &gotPID, &lockedAt, &lockedBy, &finishedAt); err != nil {
			t.Fatal(err)
		}
		if status == "cancelled" && gotPID == nil && lockedAt == nil && lockedBy == nil && finishedAt != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if status != "cancelled" || gotPID != nil || lockedAt != nil || lockedBy != nil || finishedAt == nil {
		stopWorker()
		t.Fatalf("second cancellation did not release worker: status=%s pid=%v lock=%v/%v", status, gotPID, lockedAt, lockedBy)
	}
	stopWorker()
	select {
	case <-workerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not exit after context cancellation")
	}
}

// TestCanonicalWorkerCutsTransitionGapAndCaption exercises the complete
// persisted snapshot -> worker path. The sources and database rows are
// disposable fixtures; no archive rows are removed.
func TestCanonicalWorkerCutsTransitionGapAndCaption(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	dbconn, p := openEncodeIntegrationDB(t, ctx)
	owner, project := pgtype.UUID{Bytes: uuid.New(), Valid: true}, pgtype.UUID{Bytes: uuid.New(), Valid: true}
	red, blue := pgtype.UUID{Bytes: uuid.New(), Valid: true}, pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := p.Exec(ctx, "INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)", owner, owner.String(), owner.String()+"@cut-test"); err != nil {
		p.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = p.Exec(context.Background(), "DELETE FROM users WHERE id=$1", owner); p.Close() })
	for _, v := range []struct {
		id         pgtype.UUID
		src, color string
	}{{red, "cut-red-" + red.String(), "red"}, {blue, "cut-blue-" + blue.String(), "blue"}} {
		if _, err := p.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title) VALUES($1,$2,$3,$4)", v.id, v.src, owner, v.color); err != nil {
			t.Fatal(err)
		}
	}
	downloads, exports := t.TempDir(), t.TempDir()
	ffmpeg := workerTool(t, "ffmpeg")
	for _, v := range []struct {
		id    pgtype.UUID
		color string
	}{{red, "red"}, {blue, "blue"}} {
		dir := filepath.Join(downloads, v.id.String())
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, v.id.String()+".video.mp4")
		workerRun(t, ffmpeg, "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i", "color=c="+v.color+":s=320x180:r=24:d=4", "-c:v", "libx264", "-pix_fmt", "yuv420p", path)
	}
	doc := stitch.Document{Version: stitch.CurrentVersion, Title: "cuts", FPS: 24, Width: 160, Height: 90,
		Segments: []stitch.Segment{
			{ID: "red", Type: "video", VideoID: red.String(), StartUS: 0, SourceInUS: 0, DurationUS: 2_000_000},
			{ID: "blue", Type: "video", VideoID: blue.String(), StartUS: 1_500_000, SourceInUS: 0, DurationUS: 2_000_000, Transition: &stitch.Transition{Kind: "fade", DurationUS: 500_000}},
			{ID: "gap", Type: "gap", StartUS: 3_500_000, DurationUS: 1_000_000},
		},
		Captions: []stitch.Caption{{ID: "cue", SegmentID: "blue", Text: "BLUE", StartUS: 2_000_000, EndUS: 2_900_000, Alignment: "valid", Style: stitch.CaptionStyle{WordHighlight: true, Color: "#ffffff", HighlightColor: "#00ff00", FontSize: 24, X: 80, Y: 80}, Words: []stitch.Word{{Text: "BLUE", StartUS: 2_200_000, EndUS: 2_600_000}}}},
		Overlays: []stitch.Overlay{{ID: "frame-marker", Kind: "rectangle", X: 10, Y: 10, Width: 20, Height: 15, Color: "#ff0000", Background: "#ff0000", Opacity: 1, StartUS: 1_500_000, EndUS: 2_500_000, Visible: true, Z: 5}},
	}
	if err := stitch.Validate(doc); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(doc)
	if _, err := p.Exec(ctx, "INSERT INTO stitch_projects(id,created_by,title,segments,global_filters,document,document_version,revision,editor_enabled) VALUES($1,$2,$3,'[]','[]',$4,$5,0,true)", project, owner, doc.Title, b, stitch.CurrentVersion); err != nil {
		t.Fatal(err)
	}
	store := stitch.NewStore(dbconn)
	job, err := store.QueueExport(ctx, owner, project, 0, "cut-transition-gap", stitch.RenderOptions{Format: "mp4", Quality: "high", CaptionMode: "burn", Scope: "all", WordHighlight: true})
	if err != nil {
		t.Fatal(err)
	}
	workerID := "cut-transition-gap-worker"
	claimed, err := dbconn.Queries(ctx).FindAndLockPendingStitchJob(ctx, &workerID)
	if err != nil {
		t.Fatal(err)
	}
	if claimed.ID != job.ID {
		t.Fatalf("claimed %s, wanted %s", uuidString(claimed.ID), uuidString(job.ID))
	}
	if err := processStitch(ctx, dbconn.Queries(ctx), exports, downloads, claimed); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetRenderJob(ctx, owner, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "ready" {
		t.Fatalf("job=%+v", got)
	}
	probe := workerTool(t, "ffprobe")
	var meta struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			CodecType string `json:"codec_type"`
		} `json:"streams"`
	}
	probeJSON := workerRun(t, probe, "-v", "error", "-show_entries", "format=duration:stream=codec_type", "-of", "json", got.FilePath)
	if err := json.Unmarshal([]byte(probeJSON), &meta); err != nil {
		t.Fatal(err)
	}
	dur, err := strconv.ParseFloat(meta.Format.Duration, 64)
	if err != nil {
		t.Fatal(err)
	}
	if len(meta.Streams) == 0 || math.Abs(dur-4.5) > 1.0/24.0 {
		t.Fatalf("duration/streams=%s", probeJSON)
	}
	// Verify the solid portions and the explicit black gap. The fade sample
	// must be neither pure red nor pure blue.
	samples := []struct {
		at   float64
		want string
	}{{0.5, "red"}, {1.75, "fade"}, {3.0, "blue"}, {4.0, "black"}}
	for _, sample := range samples {
		pngPath := filepath.Join(t.TempDir(), fmt.Sprintf("sample-%v.png", sample.at))
		workerRun(t, ffmpeg, "-hide_banner", "-loglevel", "error", "-y", "-ss", fmt.Sprintf("%.3f", sample.at), "-i", got.FilePath, "-frames:v", "1", pngPath)
		f, err := os.Open(pngPath)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		r, g, b, _ := img.At(80, 45).RGBA()
		switch sample.want {
		case "red":
			if r < 40000 || g > 12000 || b > 12000 {
				t.Fatalf("at %.2fs pixel=%d,%d,%d", sample.at, r, g, b)
			}
		case "black":
			if r > 12000 || g > 12000 || b > 12000 {
				t.Fatalf("gap at %.2fs pixel=%d,%d,%d", sample.at, r, g, b)
			}
		case "fade":
			if r < 18000 || b < 18000 || g > 18000 {
				t.Fatalf("fade at %.2fs pixel=%d,%d,%d", sample.at, r, g, b)
			}
		case "blue":
			if b < 40000 || r > 16000 || g > 16000 {
				t.Fatalf("blue at %.2fs pixel=%d,%d,%d", sample.at, r, g, b)
			}
		}
	}
	// During the valid word interval the caption compositor must produce a
	// green highlighted word. During the preceding pause the ordinary white
	// caption remains visible without the highlight.
	sampleCaption := func(at string) image.Image {
		pngPath := filepath.Join(t.TempDir(), "caption-"+at+".png")
		workerRun(t, ffmpeg, "-hide_banner", "-loglevel", "error", "-y", "-ss", at, "-i", got.FilePath, "-frames:v", "1", pngPath)
		f, err := os.Open(pngPath)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(f)
		_ = f.Close()
		if err != nil {
			t.Fatal(err)
		}
		return img
	}
	paused := sampleCaption("2.10")
	active := sampleCaption("2.35")
	var pausedWhite, activeGreen bool
	for y := active.Bounds().Dy() / 2; y < active.Bounds().Dy(); y++ {
		for x := 0; x < active.Bounds().Dx(); x++ {
			r, g, b, _ := active.At(x, y).RGBA()
			if g > r+12000 && g > b+12000 {
				activeGreen = true
			}
			pr, pg, pb, _ := paused.At(x, y).RGBA()
			if pr > 45000 && pg > 45000 && pb > 45000 {
				pausedWhite = true
			}
		}
	}
	if !activeGreen {
		t.Fatal("active word did not produce green highlight")
	}
	if !pausedWhite {
		t.Fatal("caption was not visible during word pause")
	}
	// Exercise the optimized frame worker against composition that depends on
	// both sides of a transition and on caption/word timing, plus the timeline end.
	for _, sample := range []struct {
		name string
		at   int64
		want string
	}{{"transition", 1_750_000, "fade"}, {"caption", 2_350_000, "highlight"}, {"end", 4_450_000, "black"}} {
		frameJob, err := store.QueueFrame(ctx, owner, project, 0, "frame-"+sample.name, stitch.RenderOptions{Format: "mp4", Quality: "high", CaptionMode: "burn", WordHighlight: true, FrameTimeUS: sample.at})
		if err != nil {
			t.Fatal(err)
		}
		workerID = "frame-" + sample.name
		claimed, err = dbconn.Queries(ctx).FindAndLockPendingStitchJob(ctx, &workerID)
		if err != nil {
			t.Fatal(err)
		}
		if claimed.ID != frameJob.ID {
			t.Fatalf("claimed frame %s, wanted %s", uuidString(claimed.ID), uuidString(frameJob.ID))
		}
		if err := processStitch(ctx, dbconn.Queries(ctx), exports, downloads, claimed); err != nil {
			t.Fatalf("render %s frame: %v", sample.name, err)
		}
		var frameSnapshot stitch.RenderSnapshot
		if err := json.Unmarshal(claimed.DocumentSnapshot, &frameSnapshot); err != nil {
			t.Fatal(err)
		}
		directPNG, err := RenderCanonicalFrame(ctx, dbconn.Queries(ctx), exports, downloads, frameSnapshot, sample.at)
		if err != nil {
			t.Fatalf("direct %s frame: %v", sample.name, err)
		}
		directImg, err := png.Decode(bytes.NewReader(directPNG))
		if err != nil {
			t.Fatalf("decode direct %s PNG: %v", sample.name, err)
		}
		result, err := store.GetRenderJob(ctx, owner, frameJob.ID)
		if err != nil {
			t.Fatal(err)
		}
		imgFile, err := os.Open(result.FilePath)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(imgFile)
		_ = imgFile.Close()
		if err != nil {
			t.Fatal(err)
		}
		if img.Bounds() != directImg.Bounds() {
			t.Fatalf("worker/direct bounds differ: %v vs %v", img.Bounds(), directImg.Bounds())
		}
		switch sample.want {
		case "fade":
			r, _, b, _ := img.At(80, 45).RGBA()
			if r < 18000 || b < 18000 {
				t.Fatalf("transition frame did not blend both sources: pixel=%d,%d", r, b)
			}
			r, g, b, _ := directImg.At(15, 15).RGBA()
			if r < 40000 || g > 12000 || b > 12000 {
				t.Fatalf("direct frame lost active vector overlay: pixel=%d,%d,%d", r, g, b)
			}
		case "highlight":
			var green bool
			for y := img.Bounds().Dy() / 2; y < img.Bounds().Dy() && !green; y++ {
				for x := 0; x < img.Bounds().Dx(); x++ {
					r, g, b, _ := img.At(x, y).RGBA()
					if g > r+12000 && g > b+12000 {
						green = true
						break
					}
				}
			}
			if !green {
				t.Fatal("caption frame lost active word highlight")
			}
		case "black":
			r, g, b, _ := img.At(80, 45).RGBA()
			if r > 12000 || g > 12000 || b > 12000 {
				t.Fatalf("timeline-end frame was not black: pixel=%d,%d,%d", r, g, b)
			}
		}
	}
}

func workerTool(t *testing.T, name string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	p := filepath.Join(`C:\bin`, name+".exe")
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("missing %s: %v", name, err)
	}
	return p
}
func workerRun(t *testing.T, path string, args ...string) string {
	out, err := exec.Command(path, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", path, err, out)
	}
	return string(out)
}
