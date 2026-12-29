package download

import (
	"testing"
	"time"
)

func TestBenignHLSLogLineFiltersOnlyKnownDemuxerInfo(t *testing.T) {
	dropped := []string{
		"[hls @ 0x55b308248400] Skip ('#EXT-X-PROGRAM-DATE-TIME:2026-10-18T18:16:33.384Z')",
		"[hls @ 0x1] Skip ('#EXT-X-DATERANGE': not yet implemented)",
		"[hls @ 0x1] Skip ('#EXT-X-VERSION': not yet implemented)",
		"[hls @ 0x1] Opening 'https://example.test/segment.ts' for reading",
	}
	for _, line := range dropped {
		if !benignHLSLogLine(line) {
			t.Errorf("expected benign line to be filtered: %q", line)
		}
	}

	retained := []string{
		"[hls @ 0x1] Error opening 'https://example.test/segment.ts' for reading",
		"[hls @ 0x1] Warning: Skip ('#EXT-X-PROGRAM-DATE-TIME': bad value)",
		"[hls @ 0x1] Error: Skip ('#EXT-X-VERSION': malformed)",
		"[mpegts @ 0x1] Opening 'segment.ts' for reading",
		"[hls @ 0x1] Opening 'segment.ts' failed",
	}
	for _, line := range retained {
		if benignHLSLogLine(line) {
			t.Errorf("expected warning/error or unrelated line to be retained: %q", line)
		}
	}
}

func TestLogPersistencePolicyThrottlesProgressByElapsedTime(t *testing.T) {
	now := time.Date(2026, time.October, 18, 12, 0, 0, 0, time.UTC)
	policy := logPersistencePolicy{now: func() time.Time { return now }}

	if !policy.shouldPersist("frame=1 fps=1") {
		t.Fatal("expected first progress update to persist")
	}
	now = now.Add(9 * time.Second)
	if policy.shouldPersist("frame=2 fps=1") {
		t.Fatal("expected progress update at 9 seconds to be throttled")
	}
	now = now.Add(time.Second)
	if !policy.shouldPersist("size=1024 time=00:00:10") {
		t.Fatal("expected progress update at 10 seconds to persist")
	}
	if !policy.shouldPersist("[hls @ 0x1] Error loading segment") {
		t.Fatal("expected error lines to bypass progress throttling")
	}
}

func TestFilteredLineStillRunsHeartbeat(t *testing.T) {
	policy := logPersistencePolicy{now: time.Now}
	heartbeats := 0
	line := "[hls @ 0x1] Skip ('#EXT-X-PROGRAM-DATE-TIME': not yet implemented)"
	if shouldPersistYTDLPLine(line, &policy, func() { heartbeats++ }) {
		t.Fatal("expected known HLS chatter to be filtered")
	}
	if heartbeats != 1 {
		t.Fatalf("expected heartbeat to run on filtered line, got %d calls", heartbeats)
	}
}
