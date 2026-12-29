package ffmpeg

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestStitchSpillCancellationCleansScratch(t *testing.T) {
	segs := make([]Segment, 24)
	fades := make([]*Transition, 24)
	for i := range segs {
		segs[i] = Segment{Type: SegmentClip, Input: "unused.mp4", Duration: 2 * time.Second, HasAudio: true}
		if i > 0 {
			fades[i] = &Transition{Type: "fade", Duration: 400 * time.Millisecond}
		}
	}
	args := StitchCommandFPSStrict(segs, fades, "out.nut", nil, nil, 32, 32, 25, ExportThreads(1)).Build()
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := spillStitchTransitions(ctx, args, dir, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
	if paths, _ := filepath.Glob(filepath.Join(dir, ".stitch-*")); len(paths) > 0 {
		t.Fatalf("scratch leaked: %v", paths)
	}
}
