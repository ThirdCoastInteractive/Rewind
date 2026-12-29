package main

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/transcription"
)

func TestRunCaptionBatchBoundsConcurrencyAndRetriesOnlyGaps(t *testing.T) {
	plans := transcription.PlanCaptionBatch(nil, 60, 10, 6)
	var active, maximum atomic.Int32
	var mu sync.Mutex
	var stored [][2]float64
	errSlice := errors.New("one slice failed")
	err := runCaptionBatch(context.Background(), plans, 3, func(_ context.Context, plan transcription.CaptionPlan) error {
		n := active.Add(1)
		for old := maximum.Load(); n > old && !maximum.CompareAndSwap(old, n); old = maximum.Load() {
		}
		defer active.Add(-1)
		time.Sleep(20 * time.Millisecond)
		if plan.Start == 20 {
			return errSlice
		}
		mu.Lock()
		stored = append(stored, [2]float64{plan.Start, plan.End})
		mu.Unlock()
		return nil
	})
	if !errors.Is(err, errSlice) {
		t.Fatalf("runCaptionBatch error = %v, want %v", err, errSlice)
	}
	if got := maximum.Load(); got != 3 {
		t.Fatalf("maximum parallel slices = %d, want 3", got)
	}
	if len(stored) != 5 {
		t.Fatalf("stored %d slices, want 5", len(stored))
	}
	remaining := transcription.PlanCaptionBatch(stored, 60, 10, 1)
	if len(remaining) != 1 || remaining[0].Start != 20 || remaining[0].End != 30 {
		t.Fatalf("retry plan = %#v, want only [20, 30]", remaining)
	}
}

func TestRunCaptionBatchStopsPublicationAfterLeaseCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	plans := transcription.PlanCaptionBatch(nil, 40, 10, 4)
	var stores atomic.Int32
	errLeaseLost := errors.New("lease lost")
	err := runCaptionBatch(ctx, plans, 1, func(ctx context.Context, plan transcription.CaptionPlan) error {
		if plan.Start == 0 {
			cancel()
			return errLeaseLost
		}
		if ctx.Err() == nil {
			stores.Add(1)
		}
		return nil
	})
	if !errors.Is(err, errLeaseLost) {
		t.Fatalf("runCaptionBatch error = %v, want %v", err, errLeaseLost)
	}
	if got := stores.Load(); got != 0 {
		t.Fatalf("published %d slices after lease loss, want 0", got)
	}
}

func TestCaptionSliceConcurrencyFollowsDeviceAndReadyPool(t *testing.T) {
	for _, tt := range []struct {
		device string
		ready  int
		want   int
	}{{"cpu", 4, 1}, {"cuda", 0, 1}, {"cuda", 1, 1}, {"cuda", 3, 3}} {
		if got := captionSliceConcurrency(tt.device, tt.ready); got != tt.want {
			t.Errorf("captionSliceConcurrency(%q, %d) = %d, want %d", tt.device, tt.ready, got, tt.want)
		}
	}
}
