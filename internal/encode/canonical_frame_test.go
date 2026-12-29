package encode

import (
	"context"
	"errors"
	"testing"

	"thirdcoast.systems/rewind/internal/stitch"
)

func TestCanonicalFrameWindowBoundsAndTransitions(t *testing.T) {
	snap := stitch.RenderSnapshot{
		Document: stitch.Document{FPS: 24},
		Resolved: []stitch.ResolvedRenderSegment{
			{ID: "first", Type: "video", StartUS: 0, DurationUS: 2_000_000},
			{ID: "second", Type: "video", StartUS: 1_500_000, DurationUS: 2_000_000, Transition: &stitch.Transition{Kind: "fade", DurationUS: 500_000}},
			{ID: "third", Type: "video", StartUS: 3_500_000, DurationUS: 8_000_000},
		},
	}
	tests := []struct {
		name               string
		at                 int64
		wantStart, wantEnd int64
		wantFrame          int64
	}{
		{name: "zero", at: 0, wantStart: 0, wantEnd: 1_000_000, wantFrame: 0},
		{name: "transition", at: 1_750_000, wantStart: 750_000, wantEnd: 2_750_000, wantFrame: 1_750_000},
		{name: "context starts inside transition", at: 2_800_000, wantStart: 1_500_000, wantEnd: 3_800_000, wantFrame: 2_800_000},
		{name: "middle remains bounded", at: 7_000_000, wantStart: 6_000_000, wantEnd: 8_000_000, wantFrame: 7_000_000},
		{name: "timeline end", at: 11_500_000, wantStart: 10_458_334, wantEnd: 11_500_000, wantFrame: 11_458_334},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			start, end, frame, err := canonicalFrameWindow(snap, tt.at)
			if err != nil {
				t.Fatal(err)
			}
			if start != tt.wantStart || end != tt.wantEnd || frame != tt.wantFrame {
				t.Fatalf("window=(%d,%d) frame=%d; want (%d,%d) frame=%d", start, end, frame, tt.wantStart, tt.wantEnd, tt.wantFrame)
			}
			if end-start >= 3_000_000 {
				t.Fatalf("frame render range is not bounded: %dµs", end-start)
			}
		})
	}
}

func TestRenderCanonicalFrameCancellationWhileWaitingForSlot(t *testing.T) {
	canonicalFrameSlots <- struct{}{}
	canonicalFrameSlots <- struct{}{}
	defer func() { <-canonicalFrameSlots; <-canonicalFrameSlots }()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := RenderCanonicalFrame(ctx, nil, "", "", stitch.RenderSnapshot{}, 0)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context cancellation while waiting for a render slot", err)
	}
}

func TestCanonicalFrameWindowRejectsInvalidTimestamps(t *testing.T) {
	snap := stitch.RenderSnapshot{Document: stitch.Document{FPS: 24}, Resolved: []stitch.ResolvedRenderSegment{{ID: "one", Type: "gap", StartUS: 0, DurationUS: 1_000_000}}}
	for _, at := range []int64{-1, 1_000_001} {
		if _, _, _, err := canonicalFrameWindow(snap, at); err == nil {
			t.Errorf("timestamp %d: expected error", at)
		}
	}
}

func TestCanonicalFrameWindowKeepsLongTransitionWhole(t *testing.T) {
	snap := stitch.RenderSnapshot{
		Document: stitch.Document{FPS: 24},
		Resolved: []stitch.ResolvedRenderSegment{
			{ID: "first", Type: "video", StartUS: 0, DurationUS: 4_000_000},
			{ID: "second", Type: "video", StartUS: 1_500_000, DurationUS: 3_500_000, Transition: &stitch.Transition{Kind: "fade", DurationUS: 2_500_000}},
		},
	}
	for _, at := range []int64{1_600_000, 2_750_000, 3_900_000} {
		start, end, frame, err := canonicalFrameWindow(snap, at)
		if err != nil {
			t.Fatalf("at %d: %v", at, err)
		}
		if start > 1_500_000 || end < 4_000_000 || frame != at {
			t.Errorf("at %d got window=(%d,%d), frame=%d; transition [1500000,4000000] must remain whole", at, start, end, frame)
		}
		sliced, err := sliceCanonicalResolved(snap.Resolved, start, end)
		if err != nil {
			t.Fatalf("slice at %d: %v", at, err)
		}
		var found bool
		for _, segment := range sliced {
			if segment.ID == "second" {
				found = segment.Transition != nil && segment.Transition.DurationUS == 2_500_000
			}
		}
		if !found {
			t.Errorf("at %d sliced render lost the full transition", at)
		}
	}
}
