package exportq

import (
	"testing"
	"time"
)

func TestStepConcurrencyUsesUIBoundsWithoutChangingRawSetting(t *testing.T) {
	tests := []struct{ current, step, want int }{
		{0, 1, 1}, {0, -1, 1}, {1, -1, 1}, {8, 1, 8}, {32, -1, 8}, {3, 1, 4},
	}
	for _, tt := range tests {
		if got := stepConcurrency(tt.current, tt.step); got != tt.want {
			t.Fatalf("stepConcurrency(%d,%d)=%d want %d", tt.current, tt.step, got, tt.want)
		}
	}
}

func TestAfterCursorFollowsListOrder(t *testing.T) {
	now := time.Now().UTC()
	q1, q2 := 1.0, 2.0
	cases := []struct {
		name string
		job  Job
		cur  cursor
		want bool
	}{
		{"processing first", Job{Status: "processing", CreatedAt: now}, cursor{Rank: 1}, false},
		{"queued after processing", Job{Status: "queued", Priority: 1, QueuePos: &q1, CreatedAt: now}, cursor{Rank: 0}, true},
		{"higher priority later", Job{Status: "queued", Priority: 101, QueuePos: &q1, CreatedAt: now}, cursor{Rank: 1, Priority: 100, QueuePos: &q1, Created: now}, true},
		{"later queue position", Job{Status: "queued", Priority: 100, QueuePos: &q2, CreatedAt: now}, cursor{Rank: 1, Priority: 100, QueuePos: &q1, Created: now}, true},
		{"null queue position sorts last", Job{Status: "queued", Priority: 100, QueuePos: nil, CreatedAt: now}, cursor{Rank: 1, Priority: 100, QueuePos: &q1, Created: now}, true},
		{"frames follow exports at same position", Job{Status: "queued", Kind: "frame", Priority: 100, QueuePos: &q1, CreatedAt: now}, cursor{Rank: 1, Priority: 100, QueuePos: &q1, Kind: "export", Created: now}, true},
		{"long renders follow shorts", Job{Status: "queued", Kind: "export", Priority: 100, QueuePos: &q1, Short: false, CreatedAt: now}, cursor{Rank: 1, Priority: 100, QueuePos: &q1, Kind: "export", Short: true, Created: now}, true},
		{"finished newest first", Job{Status: "ready", CreatedAt: now.Add(-time.Minute)}, cursor{Rank: 2, Created: now}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := afterCursor(tc.job, tc.cur); got != tc.want {
				t.Fatalf("afterCursor()=%v want %v", got, tc.want)
			}
		})
	}
}

func TestLaneOfIncludesPreviewInFrameLane(t *testing.T) {
	if laneOf("preview") != "frames" || laneOf("frame") != "frames" || laneOf("export") != "exports" {
		t.Fatal("render kind mapped to wrong lane")
	}
}

func TestSelectorScopeDefaultsToAnyKind(t *testing.T) {
	lane, kind := selectorScope("")
	if lane != "all" || kind != "" {
		t.Fatalf("empty kind lane=%s kind=%s", lane, kind)
	}
	for _, raw := range []string{"all", "any", " all "} {
		lane, kind = selectorScope(raw)
		if lane != "all" || kind != "" {
			t.Fatalf("%q lane=%s kind=%s", raw, lane, kind)
		}
	}
	if lane, kind = selectorScope("frame"); lane != "all" || kind != "frame" {
		t.Fatalf("frame lane=%s kind=%s", lane, kind)
	}
	if lane, kind = selectorScope("preview"); lane != "all" || kind != "preview" {
		t.Fatalf("preview lane=%s kind=%s", lane, kind)
	}
	if lane, kind = selectorScope("export"); lane != "exports" || kind != "export" {
		t.Fatalf("export lane=%s kind=%s", lane, kind)
	}
}
