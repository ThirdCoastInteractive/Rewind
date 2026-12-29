package clipcoverage

import (
	"math"
	"slices"
	"testing"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/captions"
)

func TestCoverageOverlappingAndAdjacentBlocks(t *testing.T) {
	e := Episode{Duration: 100}
	e.add(70, 101, "archived", "obsolete")
	e.add(5, 10, "published", "")
	e.add(-1, 7, "draft", "")
	e.add(10, 12.000001, "in_review", "")
	e.add(14, 20, "ad_read", "")
	e.add(16, 19, "dropped", "no payoff")
	e.add(25, 25, "draft", "")
	e.finish()
	if !slices.Equal(e.Uncovered, [][2]float64{{12.000001, 14}, {20, 70}}) || len(e.Blocks) != 6 {
		t.Fatalf("coverage %+v", e)
	}
	if math.Abs(e.UncoveredPct-51.999999) > 1e-10 {
		t.Fatalf("pct %f", e.UncoveredPct)
	}
	if got := e.gaps(false, false); !slices.Equal(got, [][2]float64{{0, 16}, {19, 70}}) {
		t.Fatalf("override swallowed protected intervals %v", got)
	}
}

func TestCoverageMomentsOnlyUseSignalsInsideGap(t *testing.T) {
	e := Episode{Duration: 150, VideoID: "episode",
		cues: []captions.Cue{{Start: 0, End: 28, Text: "bad match"}, {Start: 30, End: 56, Text: "new\ntopic"}, {Start: 95, End: 110, Text: "bad match"}},
		windows: []*db.CoverageWindowsRow{
			{StartTs: 0, EndTs: 70, Kind: "short", Title: "bad match"},
			{StartTs: 30, EndTs: 60, Kind: "short", Title: "New topic"},
			{StartTs: 85, EndTs: 140, Kind: "short", Title: "bad match"},
		},
		turns:  []turn{{0, 10, "A", false}, {30, 34, "A", false}, {34, 39, "B", false}, {39, 44, "A", false}},
		events: []*db.CoverageEventsRow{{StartTs: 32, EndTs: 33, Kind: "laughter", ScorePeak: .8}, {StartTs: 64, EndTs: 65, Kind: "applause"}},
	}
	e.add(0, 30, "published", "")
	e.add(60, 90, "claimed", "")
	e.add(90, 100, "dropped", "")
	e.add(110, 150, "ad_read", "")
	e.finish()
	peaks := make([]int16, 150)
	peaks[34] = 500
	if ms := e.Moments(Search{Topic: "bad match"}, peaks, 1); len(ms) > 0 {
		t.Fatalf("reused blocked text %+v", ms)
	}
	ms := Rank(e.Moments(Search{Topic: "NEW TOPIC"}, peaks, 1), 10)
	if len(ms) != 1 || ms[0].Start != 30 || ms[0].End != 60 || ms[0].Duration != 30 {
		t.Fatalf("moments %+v", ms)
	}
	for _, signal := range []string{"laughter", "volume_spike", "topic_shift", "back_and_forth", "topic_in_transcript"} {
		if !slices.Contains(ms[0].Signals, signal) {
			t.Fatalf("missing %s %+v", signal, ms)
		}
	}
	if slices.Contains(ms[0].Signals, "applause") {
		t.Fatal("outside event counted")
	}
}

func TestCoverageLongPreservesFullTopic(t *testing.T) {
	e := Episode{Duration: 8100, windows: []*db.CoverageWindowsRow{{Kind: "window", StartTs: 0, EndTs: 7800, Title: "Full segment"}}}
	ms := e.Moments(Search{Format: "long"}, nil, 0)
	if len(ms) != 1 || ms[0].Duration != 7800 {
		t.Fatal(ms)
	}
}

func TestCoverageCrossEpisodeTopicRanking(t *testing.T) {
	var all []Moment
	for _, id := range []string{"first", "second"} {
		e := Episode{VideoID: id, Duration: 100, cues: []captions.Cue{
			{Start: 0, End: 10, Text: "unrelated lead-in"},
			{Start: 10, End: 13, Text: "Hot tubs are great."},
			{Start: 40, End: 42, Text: "Hot tubs again."},
		}}
		e.add(38, 40, "claimed", "")
		e.add(42, 100, "archived", "")
		e.finish()
		all = append(all, e.Moments(Search{Topic: "hot tubs"}, nil, 0)...)
	}
	ranked := Rank(all, 20)
	if len(ranked) != 4 || ranked[0].Summary != "Hot tubs are great." || ranked[2].Duration != 2 {
		t.Fatalf("topic results %+v", ranked)
	}
}
