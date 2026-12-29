package mcp

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/showseg"
	"thirdcoast.systems/rewind/pkg/captions"
)

func TestNestContextWindowsMarksSponsorShorts(t *testing.T) {
	parentID := pgtype.UUID{Valid: true, Bytes: [16]byte{1}}
	parent := &db.ListContextWindowsForVideoRow{ID: parentID, Title: "the show", StartTs: 0, EndTs: 100, Kind: "window"}
	short := &db.ListContextWindowsForVideoRow{Title: "Use code Lucy", StartTs: 10, EndTs: 25, Kind: "short", ParentID: parentID}
	covered := &db.ListContextWindowsForVideoRow{Title: "chapter", Summary: "the host talks", StartTs: 0, EndTs: 10, Kind: "window"}
	labels := showseg.LabelRanges([]captions.Cue{{Start: 0, End: 8, Text: "sponsored by PrizePicks"}}, nil)
	got := nestContextWindows([]*db.ListContextWindowsForVideoRow{parent, short, covered}, labels)
	if len(got) != 2 || got[0].ContentKind != "talk" || len(got[0].Shorts) != 1 || got[0].Shorts[0].ContentKind != "ad_read" {
		t.Fatalf("parent %+v shorts %+v", got[0].ContentKind, got[0].Shorts)
	}
	if got[1].ContentKind != "ad_read" {
		t.Fatalf("coverage %s", got[1].ContentKind)
	}
}

func TestCompactClipCandidateSkipsSponsorWindow(t *testing.T) {
	dur := int32(180)
	row := &db.SearchTranscriptsRow{Title: "fixture", Uploader: "Jeremy", Media: "video", DurationSeconds: &dur}
	hit := passageCandidate{
		Timestamp: 10, ContextStart: 5, ContextEnd: 20, MatchEvidence: "the line",
		Cues:    []captions.Cue{{Start: 10, End: 12, Text: "the line"}},
		Windows: []contextSpan{{ID: "cw1", Start: 5, End: 20}},
	}
	windows := []*db.ListContextWindowsForVideoRow{{StartTs: 5, EndTs: 20, Title: "PrizePicks sponsor read"}}
	got := compactClipCandidate(row, hit, windows, nil)
	seg := got["segment"].(planSegmentInput)
	if seg.ContextWindowID != "" {
		t.Fatalf("cited ad window %q", seg.ContextWindowID)
	}
	if len(got["context_windows"].([]map[string]any)) != 0 {
		t.Fatalf("listed ad window %#v", got["context_windows"])
	}
}
