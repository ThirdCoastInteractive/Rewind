package ffmpeg

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Opt-in real FFmpeg comparison; ordinary unit runs do not render this workload.
func TestStitchTransitionMemory(t *testing.T) {
	if os.Getenv("REWIND_MEMORY_BENCHMARK") != "1" {
		t.Skip("opt-in memory comparison")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	dir := t.TempDir()
	source := filepath.Join(dir, "source.nut")
	if msg, err := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=s=640x360:r=25:d=2", "-f", "lavfi", "-i", "sine=frequency=415:sample_rate=48000:duration=2", "-c:v", "ffv1", "-threads", "1", "-c:a", "pcm_f32le", source).CombinedOutput(); err != nil {
		t.Fatalf("source: %v %s", err, msg)
	}
	segs := make([]Segment, 24)
	fades := make([]*Transition, 24)
	for i := range segs {
		segs[i] = Segment{Type: SegmentClip, Input: source, Duration: 2 * time.Second, HasAudio: true}
		if i > 0 {
			fades[i] = &Transition{Type: "fade", Duration: 400 * time.Millisecond}
		}
	}
	opts := []Option{VideoCodec("libx264"), Preset("ultrafast"), CRF(0), AudioCodec("pcm_f32le"), ExportThreads(2)}
	peak := func(procs []*Process) int64 {
		var n int64
		for _, p := range procs {
			if p.cmd.ProcessState != nil {
				if usage, ok := p.cmd.ProcessState.SysUsage().(*syscall.Rusage); ok && usage.Maxrss > n {
					n = usage.Maxrss
				}
			}
		}
		return n
	}
	baseline, err := Start(ctx, StitchCommandFPSStrict(segs, fades, filepath.Join(dir, "original.nut"), nil, nil, 640, 360, 25, opts...).Build(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = baseline.Wait(); err != nil {
		t.Fatal(err)
	}
	var procs []*Process
	if err = RunStitchExport(ctx, segs, fades, filepath.Join(dir, "disk.nut"), nil, nil, 640, 360, 25, true, func(p *Process) error { procs = append(procs, p); return nil }, nil, opts...); err != nil {
		t.Fatal(err)
	}
	before, after := peak([]*Process{baseline}), peak(procs)
	t.Logf("peak FFmpeg RSS: original=%d KiB disk-backed=%d KiB processes=%d", before, after, len(procs))
	if len(procs) < 2 || before <= 0 || after <= 0 || after >= before {
		t.Fatalf("disk-backed path did not reduce peak memory")
	}
}
