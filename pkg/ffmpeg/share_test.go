package ffmpeg

import (
	"context"
	"slices"
	"testing"
	"time"
)

func TestPrepareArgsLeavesInteractiveFFmpegAlone(t *testing.T) {
	in := []string{"-hide_banner", "-y", "-i", "in.mp4", "out.mp4"}
	got := prepareArgs(context.Background(), in)
	if !slices.Equal(got, in) {
		t.Fatalf("prepareArgs changed interactive ffmpeg: %v", got)
	}
}

func TestWithHostShareSlotHonorsCancellationWhileWaiting(t *testing.T) {
	ctx := WithHostShare(context.Background(), 1)
	entered := make(chan struct{})
	release := make(chan struct{})
	firstDone := make(chan error, 1)
	go func() {
		firstDone <- WithHostShareSlot(ctx, func() error {
			close(entered)
			<-release
			return nil
		})
	}()
	<-entered

	waitCtx, cancel := context.WithCancel(ctx)
	secondDone := make(chan error, 1)
	go func() {
		secondDone <- WithHostShareSlot(waitCtx, func() error { return nil })
	}()
	cancel()
	select {
	case err := <-secondDone:
		if err != context.Canceled {
			t.Fatalf("waiting call error = %v, want context canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("waiting call did not honor cancellation")
	}
	close(release)
	if err := <-firstDone; err != nil {
		t.Fatalf("holder error = %v", err)
	}
}

func TestPrepareArgsKeepsExplicitHwaccel(t *testing.T) {
	in := []string{"-hwaccel", "cuda", "-i", "in.mp4", "out.mp4"}
	got := prepareArgs(context.Background(), in)
	if !slices.Equal(got, in) {
		t.Fatalf("prepareArgs changed explicit hwaccel: %v", got)
	}
}

func TestPrepareArgsHostShareCapsThreads(t *testing.T) {
	ctx := WithHostShare(context.Background(), 2)
	got := prepareArgs(ctx, []string{"-hide_banner", "-y", "-ss", "1.000", "-i", "in.mp4", "out.jpg"})
	want := []string{"-hide_banner", "-y", "-ss", "1.000", "-hwaccel", "none", "-threads", "2", "-filter_threads", "2", "-i", "in.mp4", "out.jpg"}
	if !slices.Equal(got, want) {
		t.Fatalf("prepareArgs = %v, want %v", got, want)
	}
}

func TestWithHostShareClampsThreads(t *testing.T) {
	ctx := WithHostShare(context.Background(), 99)
	cfg, ok := hostShareFrom(ctx)
	if !ok || cfg.Threads != 8 {
		t.Fatalf("threads = %+v ok=%v", cfg, ok)
	}
	ctx = WithHostShare(context.Background(), 0)
	cfg, ok = hostShareFrom(ctx)
	if !ok || cfg.Threads != 2 {
		t.Fatalf("zero threads = %+v ok=%v", cfg, ok)
	}
}
