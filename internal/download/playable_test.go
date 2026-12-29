package download

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

func TestSnapshotLeavesSpool(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "grow.mp4.part")
	body := bytes.Repeat([]byte("a"), 2048)
	if err := os.WriteFile(src, body, 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "snap.mp4")
	if err := snapshotCapturedBytes(src, dst); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(body) {
		t.Fatalf("snapshot=%d want %d", len(got), len(body))
	}
	left, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != len(body) {
		t.Fatalf("spool was changed: %d", len(left))
	}
}

func TestSnapshotLimitDropsTornTSPacket(t *testing.T) {
	if got := snapshotLimit("grow.ts.part", 188*10+10); got != 188*10 {
		t.Fatalf("ts limit=%d", got)
	}
	if got := snapshotLimit("grow.mp4.part", 2000); got != 2000 {
		t.Fatalf("mp4 limit=%d", got)
	}
	if got := snapshotLimit("grow.ts", minPartialBytes-1); got >= minPartialBytes {
		t.Fatalf("short ts limit=%d", got)
	}
}

func TestGrowingCapturePrefersLargest(t *testing.T) {
	part := captureFile{path: "grow.ts.part", size: 9000, part: true}
	small := captureFile{path: "short.mp4", size: 2000, part: false}
	got, ok := growingCapturePath([]captureFile{part, small})
	if !ok || got != "grow.ts.part" {
		t.Fatalf("capture=%q ok=%v", got, ok)
	}
	if _, ok = growingCapturePath(nil); ok {
		t.Fatal("empty dir has no capture")
	}
}

func TestPlayableMasterIsFaststartName(t *testing.T) {
	got := playableMasterName("abc")
	if got != "abc.video.mp4" {
		t.Fatalf("master=%s", got)
	}
	if len(got) >= 5 && got[len(got)-5:] == ".part" {
		t.Fatal(".part stored as video_path")
	}
}

func TestRemuxMapsOnlyMP4CompatibleAudioAndVideoStreams(t *testing.T) {
	args := strings.Join(remuxArgs("capture.ts", "master.mp4", true), " ")
	for _, want := range []string{"-map 0:v?", "-map 0:a?", "-c copy", "-bsf:a aac_adtstoasc", "-movflags +faststart"} {
		if !strings.Contains(args, want) {
			t.Errorf("remux args missing %q: %s", want, args)
		}
	}
	if strings.Contains(args, "-map 0 ") {
		t.Fatalf("remux still maps timed metadata/data streams: %s", args)
	}
	withoutADTS := strings.Join(remuxArgs("capture.mp4", "master.mp4", false), " ")
	if strings.Contains(withoutADTS, "aac_adtstoasc") {
		t.Fatalf("non-TS remux unexpectedly applies AAC transport-stream filter: %s", withoutADTS)
	}
}

func TestReplaceFileOverwrites(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "master.mp4")
	if err := os.WriteFile(dest, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(dir, "new.mp4")
	if err := os.WriteFile(tmp, []byte("new-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := replaceFile(tmp, dest); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new-bytes" {
		t.Fatalf("dest=%s", got)
	}
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Fatal("temp master still present")
	}
	if _, err := os.Stat(dest + ".replacing"); !os.IsNotExist(err) {
		t.Fatal("replace backup still present")
	}
}

func TestTransportPrefixRemuxStopsAtSnapshotAndLeavesSpoolIntact(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s unavailable", tool)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dir := t.TempDir()
	src := filepath.Join(dir, "kick, live.mp4.part")
	dst := filepath.Join(dir, "preview.tmp")
	cmd := exec.CommandContext(ctx, "ffmpeg", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=s=160x90:r=25",
		"-f", "lavfi", "-i", "sine=sample_rate=48000", "-t", "6",
		"-c:v", "libx264", "-g", "25", "-c:a", "aac", "-f", "mpegts", src)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v: %s", err, out)
	}
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	// Take a snapshot mid-packet, then simulate more bytes arriving
	// before FFmpeg actually opens the file.
	if err := os.Truncate(src, int64(len(data)/2)); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := remuxCapture(ctx, src, info, dst); err != nil {
		t.Fatal(err)
	}
	probe, err := ffmpeg.Probe(ctx, dst)
	if err != nil || probe.Duration < 1 || probe.Duration > 5 || probe.VideoCodec != "h264" || probe.AudioCodec != "aac" {
		t.Fatalf("expected bounded audio/video prefix, probe=%+v err=%v", probe, err)
	}
	file, err := os.Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	header := make([]byte, 128)
	if _, err := io.ReadFull(file, header); err != nil || !bytes.Contains(header, []byte("moov")) {
		t.Fatalf("missing front MP4 index: %v", err)
	}
	if got, err := os.ReadFile(src); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("spool changed: %v", err)
	}
}

func TestRemuxSlotSkipsOverlap(t *testing.T) {
	var slot remuxSlot
	if !slot.tryStart() {
		t.Fatal("first remux did not start")
	}
	if slot.tryStart() {
		t.Fatal("second remux overlapped the first")
	}
	slot.done()
	if !slot.tryStart() {
		t.Fatal("remux did not start after the previous one finished")
	}
}

func TestGrowingRemuxSemaphoreIsSingleAndCancelable(t *testing.T) {
	ctx := context.Background()
	if err := acquireGrowingRemux(ctx); err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := acquireGrowingRemux(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatalf("second remux error=%v", err)
	}
	releaseGrowingRemux()
	if err := acquireGrowingRemux(ctx); err != nil {
		t.Fatalf("remux slot did not release: %v", err)
	}
	releaseGrowingRemux()
}

func TestRemuxSlotSkipsUnchangedAndBacksOffAfterCompletion(t *testing.T) {
	file := filepath.Join(t.TempDir(), "capture.mp4")
	if err := os.WriteFile(file, []byte("capture"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	var slot remuxSlot
	now := time.Now()
	if !slot.shouldRun(file, info, now) {
		t.Fatal("first snapshot should run")
	}
	slot.record(file, info, 5*time.Second, now, true)
	if slot.shouldRun(file, info, now.Add(time.Minute)) {
		t.Fatal("unchanged snapshot should be skipped")
	}
	if err := os.WriteFile(file, []byte("capture grew"), 0o644); err != nil {
		t.Fatal(err)
	}
	changed, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if !slot.shouldRun(file, changed, now.Add(50*time.Second)) {
		t.Fatal("snapshot after 50 second cooldown should run")
	}
	for elapsed, want := range map[time.Duration]time.Duration{
		8 * time.Second:  30 * time.Second,
		time.Minute:      time.Minute,
		21 * time.Minute: 3 * time.Minute,
	} {
		slot.record(file, info, elapsed, now, true)
		if slot.shouldRun(file, changed, now.Add(want-time.Second)) || !slot.shouldRun(file, changed, now.Add(want)) {
			t.Fatalf("after %v remux expected %v cooldown", elapsed, want)
		}
	}
}

func TestFinalDurationOnlyAfterProbe(t *testing.T) {
	if _, ok := finalDurationSeconds(0); ok {
		t.Fatal("missing probe wrote duration_seconds")
	}
	seconds, ok := finalDurationSeconds(42.4)
	if !ok || seconds != 42 {
		t.Fatalf("close seconds=%d ok=%v", seconds, ok)
	}
	seconds, ok = finalDurationSeconds(42.6)
	if !ok || seconds != 43 {
		t.Fatalf("rounded seconds=%d ok=%v", seconds, ok)
	}
}

func TestCandidateKeepsArchive(t *testing.T) {
	tests := []struct {
		name        string
		exists      bool
		existing    float64
		existingOK  bool
		candidate   float64
		candidateOK bool
		want        bool
	}{
		{name: "new master", candidate: 12, candidateOK: true, want: true},
		{name: "longer prefix", exists: true, existing: 10, existingOK: true, candidate: 12, candidateOK: true, want: true},
		{name: "equal duration", exists: true, existing: 10, existingOK: true, candidate: 10, candidateOK: true, want: true},
		{name: "shorter prefix", exists: true, existing: 12, existingOK: true, candidate: 10, candidateOK: true, want: false},
		{name: "existing probe failed", exists: true, candidate: 12, candidateOK: true, want: false},
		{name: "candidate probe failed", exists: true, existing: 10, existingOK: true, want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := candidateKeepsArchive(tc.existing, tc.existingOK, tc.candidate, tc.candidateOK, tc.exists); got != tc.want {
				t.Fatalf("candidateKeepsArchive()=%v want %v", got, tc.want)
			}
		})
	}
}

func TestUnknownOrFailedFinalProbeClosesWithoutDuration(t *testing.T) {
	if got := closeDurationSeconds(nil); got != nil {
		t.Fatalf("failed probe wrote duration %d", *got)
	}
	zero := 0.0
	if got := closeDurationSeconds(&zero); got != nil {
		t.Fatalf("unknown duration wrote %d", *got)
	}
	valid := 17.6
	if got := closeDurationSeconds(&valid); got == nil || *got != 18 {
		t.Fatalf("valid duration=%v", got)
	}
}
