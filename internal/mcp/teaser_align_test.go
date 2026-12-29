package mcp

import (
	"math"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/captions"
)

func TestAlignTeaserToCueUsesSpokenLine(t *testing.T) {
	cues := []captions.Cue{
		{Start: 101, End: 104, Text: "welcome back everybody"},
		{Start: 124, End: 127, Text: "that's the joke"},
		{Start: 128, End: 130, Text: "thanks for watching"},
	}
	ts, start, end, ok := alignTeaserToCue(cues, "that's the joke", 100, 130)
	if !ok || ts != 124 {
		t.Fatalf("matched=%v timestamp=%v, want 124", ok, ts)
	}
	if end <= start || end-start >= 30 || (start == 100 && end == 130) {
		t.Fatalf("30-second short remained: start=%v end=%v", start, end)
	}
	if math.Abs(start-(124-0.15)) > 1e-9 || math.Abs(end-(127+0.25)) > 1e-9 {
		t.Fatalf("spoken beat start=%v end=%v", start, end)
	}

	parentID := mustTestUUID("11111111-1111-1111-1111-111111111111")
	shortID := mustTestUUID("22222222-2222-2222-2222-222222222222")
	videoID := mustTestUUID("33333333-3333-3333-3333-333333333333")
	parent := nestedContextWindow{ListContextWindowsForVideoRow: &db.ListContextWindowsForVideoRow{ID: parentID, VideoID: videoID, Title: "Studio Banter", Kind: "window"}}
	sh := &db.ListContextWindowsForVideoRow{ID: shortID, VideoID: videoID, ParentID: parentID, Title: "Casio punch", Hook: "that's the joke", StartTs: 100, EndTs: 130, Kind: "short"}
	got := teaserCandidateFromShort(parent, sh, cues)
	if got["timestamp"] != 124.0 {
		t.Fatalf("timestamp %v", got["timestamp"])
	}
	if got["bounds_source"] != "context_window" || got["window_start"] != 100.0 || got["window_end"] != 130.0 {
		t.Fatalf("bounds: %#v", got)
	}
	seg, ok := got["segment"].(planSegmentInput)
	if !ok || seg.Start != 100 || seg.End != 130 {
		t.Fatalf("complete short was truncated to hook: %+v", got["segment"])
	}
	evidence, ok := seg.MatchEvidence.(map[string]any)
	if !ok || evidence["timestamp"] != 124.0 {
		t.Fatalf("evidence timestamp: %#v", seg.MatchEvidence)
	}
	if _, _, _, matched := alignTeaserToCue(cues, "unrelated topic", 100, 130); matched {
		t.Fatal("unrelated evidence matched a cue")
	}
}

func TestAlignTeaserToCueExtendsShortCue(t *testing.T) {
	cues := []captions.Cue{
		{Start: 10, End: 10.2, Text: "ha"},
		{Start: 10.5, End: 12, Text: "next line"},
	}
	ts, start, end, ok := alignTeaserToCue(cues, "ha", 10, 12)
	if !ok || ts != 10 {
		t.Fatalf("matched=%v timestamp=%v", ok, ts)
	}
	if math.Abs(start-(10-0.15)) > 1e-9 || math.Abs(end-(10.5+0.25)) > 1e-9 {
		t.Fatalf("short cue beat start=%v end=%v", start, end)
	}
}

func TestAlignTeaserKeepsWindowWhenNothingMatches(t *testing.T) {
	parent := nestedContextWindow{ListContextWindowsForVideoRow: &db.ListContextWindowsForVideoRow{ID: pgtype.UUID{}, Title: "Chapter"}}
	sh := &db.ListContextWindowsForVideoRow{Title: "Beat", Hook: "no such line", StartTs: 100, EndTs: 130}
	got := teaserCandidateFromShort(parent, sh, []captions.Cue{{Start: 124, End: 127, Text: "that's the joke"}})
	if got["bounds_source"] != "context_window" || got["timestamp"] != 100.0 {
		t.Fatalf("unmatched candidate: %#v", got)
	}
	seg := got["segment"].(planSegmentInput)
	if seg.Start != 100 || seg.End != 130 {
		t.Fatalf("segment: %+v", seg)
	}
}

func TestAlignTeaserDropsZeroZeroWhenWindowIsEmpty(t *testing.T) {
	parent := nestedContextWindow{ListContextWindowsForVideoRow: &db.ListContextWindowsForVideoRow{Title: "Chapter"}}
	sh := &db.ListContextWindowsForVideoRow{Title: "Empty", Hook: "no such line", StartTs: 0, EndTs: 0}
	if got := teaserCandidateFromShort(parent, sh, []captions.Cue{{Start: 124, End: 127, Text: "that's the joke"}}); got != nil {
		t.Fatalf("empty window with no cue match returned: %#v", got)
	}
	matched := &db.ListContextWindowsForVideoRow{Title: "Beat", Hook: "that's the joke", StartTs: 0, EndTs: 0}
	got := teaserCandidateFromShort(parent, matched, []captions.Cue{{Start: 4, End: 6, Text: "that's the joke"}})
	if got == nil || got["bounds_source"] != "transcript_cue" {
		t.Fatalf("cue beat discarded: %#v", got)
	}
	seg := got["segment"].(planSegmentInput)
	if seg.Start == 0 && seg.End == 0 || !(seg.End > seg.Start) {
		t.Fatalf("segment: %+v", seg)
	}
}
