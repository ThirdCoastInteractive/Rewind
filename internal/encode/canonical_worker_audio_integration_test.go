//go:build integration

package encode

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"math"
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
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestCanonicalWorkerExportAndProxyCensorAudio(t *testing.T) {
	dsn := encodeIntegrationDatabaseDSN()
	if err := requireVerificationDSN(dsn); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ENCODE_INTEGRATION_DSN", dsn)
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	ctx = runtimecfg.WithSnapshot(ctx, runtimecfg.Snapshot{"processing.export_threads": 1})
	dbc, pool := openEncodeIntegrationDB(t, ctx)

	owner := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	project := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	video := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := pool.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)`, owner, owner.String(), owner.String()+"@worker-audio.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,duration_seconds) VALUES($1,$2,$3,'worker audio source',2)`, video, "worker-audio-"+video.String(), owner); err != nil {
		t.Fatal(err)
	}
	cuesJSON := []byte(`[{"start":0,"end":2,"text":"fixture","words":[{"text":"fixture","start":0.75,"end":1.25}]}]`)
	if _, err := pool.Exec(ctx, `INSERT INTO video_transcripts(video_id,lang,format,text,raw,cues) VALUES($1,'en','json','fixture','', $2)`, video, cuesJSON); err != nil {
		t.Fatalf("insert timed transcript fixture: %v", err)
	}

	downloads, exports := t.TempDir(), t.TempDir()
	videoDir := filepath.Join(downloads, video.String())
	if err := os.MkdirAll(videoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	inputPath := filepath.Join(videoDir, video.String()+".video.mp4")
	ffmpeg := workerTool(t, "ffmpeg")
	workerRun(t, ffmpeg,
		"-hide_banner", "-loglevel", "error", "-y",
		"-filter_threads", "1", "-filter_complex_threads", "1",
		"-f", "lavfi", "-i", "color=c=black:s=320x180:r=24:d=2",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=2",
		"-map", "0:v:0", "-map", "1:a:0", "-shortest",
		"-c:v", "libx264", "-threads", "1", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-b:a", "128k", "-ar", "48000", inputPath,
	)

	doc := stitch.Document{
		Version: stitch.CurrentVersion, Title: "worker audio fixture", FPS: 24, Width: 320, Height: 180,
		Segments: []stitch.Segment{{ID: "source", Type: "video", VideoID: video.String(), StartUS: 0, SourceInUS: 0, DurationUS: 2_000_000}},
	}
	if err := stitch.Validate(doc); err != nil {
		t.Fatal(err)
	}
	docJSON, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO stitch_projects(id,created_by,title,segments,global_filters,document,document_version,revision,editor_enabled) VALUES($1,$2,$3,'[]','[]',$4,$5,0,true)`, project, owner, doc.Title, docJSON, stitch.CurrentVersion); err != nil {
		t.Fatal(err)
	}
	store := stitch.NewStore(dbc)
	modes := []struct {
		name string
		opt  censor.Options
	}{
		{name: "off", opt: censor.Options{Enabled: false, Extra: "fixture"}},
		{name: "silence", opt: censor.Options{Enabled: true, Mode: "silence", Mask: "asterisks", Extra: "fixture"}},
		{name: "tone", opt: censor.Options{Enabled: true, Mode: "tone", Mask: "asterisks", ToneHz: 1000, Extra: "fixture"}},
	}
	probe := workerTool(t, "ffprobe")
	for _, tc := range modes {
		t.Run(tc.name, func(t *testing.T) {
			job, err := store.QueueExport(ctx, owner, project, 0, "worker-audio-"+tc.name, stitch.RenderOptions{
				Format: "mp4", Quality: "high", CaptionMode: "none", Scope: "all", Censor: &tc.opt,
			})
			if err != nil {
				t.Fatal(err)
			}
			var snapshot stitch.RenderSnapshot
			if err := json.Unmarshal(job.Document, &snapshot); err != nil {
				t.Fatalf("decode queued snapshot: %v", err)
			}
			if tc.name == "off" && len(snapshot.Timeline.CensorIntervals) != 0 {
				t.Fatalf("disabled censor unexpectedly resolved intervals: %+v", snapshot.Timeline.CensorIntervals)
			}
			if tc.name != "off" && (len(snapshot.Timeline.CensorIntervals) != 1 || snapshot.Timeline.CensorIntervals[0].Word != "fixture") {
				t.Fatalf("queued snapshot did not resolve timed fixture word: %+v", snapshot.Timeline.CensorIntervals)
			}

			workerID := "worker-audio-" + tc.name
			claimed, err := dbc.Queries(ctx).FindAndLockPendingStitchJob(ctx, &workerID)
			if err != nil {
				t.Fatal(err)
			}
			if claimed.ID != job.ID {
				t.Fatalf("claimed job %s, want %s", uuidString(claimed.ID), uuidString(job.ID))
			}
			if err := processStitch(ctx, dbc.Queries(ctx), exports, downloads, claimed); err != nil {
				t.Fatalf("process worker export: %v", err)
			}
			result, err := store.GetRenderJob(ctx, owner, job.ID)
			if err != nil {
				t.Fatal(err)
			}
			if result.Status != "ready" || result.FilePath == "" {
				t.Fatalf("worker export status=%q path=%q error=%q", result.Status, result.FilePath, result.Error)
			}
			durationRaw := workerRun(t, probe, "-v", "error", "-show_entries", "format=duration", "-of", "default=nw=1:nk=1", result.FilePath)
			if duration, err := strconv.ParseFloat(strings.TrimSpace(durationRaw), 64); err != nil || math.Abs(duration-2) > 0.15 {
				t.Fatalf("worker duration=%q err=%v", strings.TrimSpace(durationRaw), err)
			}
			workerPCM := decodeWorkerAudio(t, ctx, ffmpeg, result.FilePath, nil)
			assertWorkerAudioCensorMode(t, "worker export", tc.name, workerPCM)

			proxy, err := RenderCanonicalProxy(ctx, dbc.Queries(ctx), exports, downloads, snapshot, 1_000_000, 2_000_000)
			if err != nil {
				t.Fatalf("render direct proxy: %v", err)
			}
			proxyPCM := decodeWorkerAudio(t, ctx, ffmpeg, "pipe:0", bytes.NewReader(proxy))
			assertWorkerAudioCensorMode(t, "direct proxy", tc.name, proxyPCM)
		})
	}
}

func decodeWorkerAudio(t *testing.T, ctx context.Context, ffmpeg, input string, stdin *bytes.Reader) []byte {
	t.Helper()
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error"}
	if input == "pipe:0" {
		args = append(args, "-i", "pipe:0")
	} else {
		args = append(args, "-i", input)
	}
	args = append(args, "-threads", "1", "-filter_threads", "1", "-filter_complex_threads", "1", "-vn", "-ac", "1", "-ar", "48000", "-f", "f32le", "pipe:1")
	cmd := exec.CommandContext(ctx, ffmpeg, args...)
	if stdin != nil {
		cmd.Stdin = stdin
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("decode worker audio: %v: %s", err, stderr.String())
	}
	return stdout.Bytes()
}

func assertWorkerAudioCensorMode(t *testing.T, path, mode string, pcm []byte) {
	t.Helper()
	out440, out1000 := proxyToneEnergy(pcm, 0.3, 0.5)
	inside440, inside1000 := proxyToneEnergy(pcm, 0.9, 1.1)
	post440, post1000 := proxyToneEnergy(pcm, 1.5, 1.7)
	outsideRMS, outsideSamples := workerAudioRMS(pcm, 0.3, 0.5)
	insideRMS, insideSamples := workerAudioRMS(pcm, 0.9, 1.1)
	postRMS, postSamples := workerAudioRMS(pcm, 1.5, 1.7)
	const minWindowSamples = 9000
	if outsideSamples < minWindowSamples || insideSamples < minWindowSamples || postSamples < minWindowSamples {
		t.Fatalf("%s %s PCM windows are too short: outside=%d inside=%d post=%d", path, mode, outsideSamples, insideSamples, postSamples)
	}
	if outsideRMS < 0.005 || postRMS < 0.005 {
		t.Fatalf("%s %s source is silent outside the censor span: RMS outside=%.6f post=%.6f", path, mode, outsideRMS, postRMS)
	}
	if out440 < out1000*4 || post440 < post1000*4 {
		t.Fatalf("%s %s outside span lost 440Hz source: before=(%.3f,%.3f) after=(%.3f,%.3f)", path, mode, out440, out1000, post440, post1000)
	}
	switch mode {
	case "off":
		if insideRMS < 0.005 || inside440 < inside1000*4 {
			t.Fatalf("%s disabled censor changed source tone: RMS=%.6f 440=%.3f 1000=%.3f", path, insideRMS, inside440, inside1000)
		}
	case "silence":
		if outsideRMS <= 0 || insideRMS >= outsideRMS*0.08 {
			t.Fatalf("%s silence span RMS %.6f is not quiet relative to source %.6f", path, insideRMS, outsideRMS)
		}
	case "tone":
		if insideRMS < 0.005 || inside1000 < inside440*4 {
			t.Fatalf("%s tone span did not replace 440Hz: RMS=%.6f 440=%.3f 1000=%.3f", path, insideRMS, inside440, inside1000)
		}
	default:
		t.Fatalf("unknown censor mode %q", mode)
	}
}

func workerAudioRMS(pcm []byte, start, end float64) (float64, int) {
	const sampleRate = 48000
	first, last := int(start*sampleRate), int(end*sampleRate)
	var sum float64
	count := 0
	for i := first; i < last; i++ {
		off := i * 4
		if off+4 > len(pcm) {
			break
		}
		sample := float64(math.Float32frombits(binary.LittleEndian.Uint32(pcm[off : off+4])))
		sum += sample * sample
		count++
	}
	if count == 0 {
		return 0, 0
	}
	return math.Sqrt(sum / float64(count)), count
}
