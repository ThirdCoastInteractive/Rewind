package encode

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

func TestExportPreparesToneControl(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	job := newCensorJob(nil, []byte(`{"censor":{"enabled":true,"mode":"tone","tone_hz":1000}}`))
	job.precomputeTone = true
	seedCensorWord(job)
	seg := &ffmpeg.Segment{Type: ffmpeg.SegmentClip, Input: "input.mp4", HasAudio: true, Duration: 5 * time.Second}
	if err := job.apply(context.Background(), seg, "vid", 8*time.Second, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if seg.CensorControl == "" || len(seg.AudioFilters) != 0 {
		t.Fatalf("segment: %#v", seg)
	}
	path := seg.CensorControl
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	args := strings.Join(ffmpeg.StitchCommandFPS([]ffmpeg.Segment{*seg}, nil, "out.mp4", nil, nil, 320, 180, 30).Build(), " ")
	if !strings.Contains(args, "amultiply") || strings.Contains(args, "aeval=") || !strings.Contains(args, path) {
		t.Fatalf("unexpected graph: %s", args)
	}
	job.cleanup()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("control not removed: %v", err)
	}
}

func TestPreparedControlCoversSpeedChangedOutput(t *testing.T) {
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe unavailable")
	}
	for _, speed := range []float64{0.5, 2} {
		job := newCensorJob(nil, []byte(`{"censor":{"enabled":true,"mode":"tone","tone_hz":1000}}`))
		job.precomputeTone = true
		seedCensorWord(job)
		seg := &ffmpeg.Segment{HasAudio: true, Duration: 5 * time.Second, Speed: speed}
		if err := job.apply(context.Background(), seg, "vid", 8*time.Second, 5*time.Second); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "default=noprint_wrappers=1:nokey=1", seg.CensorControl).Output()
		if err != nil {
			t.Fatal(err)
		}
		duration, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
		if err != nil || duration < 5 {
			t.Fatalf("speed %v: duration %q: %v", speed, out, err)
		}
		job.cleanup()
	}
}
