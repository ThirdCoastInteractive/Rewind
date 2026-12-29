package mcp

import (
	"testing"

	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/pkg/captions"
)

func TestPickSpeakerReel(t *testing.T) {
	turns := make([]analysistimeline.Turn, 0, 16)
	for i := 0; i < 12; i++ {
		start := float64(i) * 20
		turns = append(turns, analysistimeline.Turn{Start: start, End: start + 10, Speaker: "Host"})
	}
	turns = append(turns,
		analysistimeline.Turn{Start: 1000, End: 1002, Speaker: "Host"},
		analysistimeline.Turn{Start: 3000, End: 3040, Speaker: "Guest"},
		analysistimeline.Turn{Start: 4000, End: 4100, Speaker: " guest "},
	)

	got := pickSpeakerReel(turns, " hOsT ", 0, nil)
	if len(got) != 10 {
		t.Fatalf("got %d snippets, want at most 10 and the ten longest", len(got))
	}
	for i, snip := range got {
		dur := snip.End - snip.Start
		if dur < 3 || dur > 8 {
			t.Fatalf("snippet %d duration %v", i, dur)
		}
		wantStart := float64(i) * 20
		if snip.Start != wantStart || snip.End != wantStart+8 {
			t.Fatalf("snippet %d = %+v, want start %v end %v", i, snip, wantStart, wantStart+8)
		}
		if i > 0 && snip.Start < got[i-1].Start {
			t.Fatal("snippets are not in time order")
		}
		for j := 0; j < i; j++ {
			if snippetsCloserThanGap(got[j], snip) {
				t.Fatalf("snippets %d and %d overlap or sit closer than 0.5s: %+v %+v", j, i, got[j], snip)
			}
		}
		if snip.Start == 1000 || snip.Start >= 3000 {
			t.Fatalf("kept a skipped turn: %+v", snip)
		}
	}

	if n := len(pickSpeakerReel(turns, "Host", 100, nil)); n != 10 {
		t.Fatalf("cap = %d, want 10", n)
	}
	if n := len(pickSpeakerReel(turns, "Host", -2, nil)); n != 10 {
		t.Fatalf("default = %d, want 10", n)
	}
	if n := len(pickSpeakerReel(turns, "Host", 3, nil)); n != 3 {
		t.Fatalf("limit = %d, want 3", n)
	}

	short := pickSpeakerReel([]analysistimeline.Turn{
		{Start: 0, End: 3, Speaker: "Host"},
		{Start: 10, End: 12, Speaker: "Host"},
	}, "host", 10, nil)
	if len(short) != 1 || short[0].End-short[0].Start != 3 {
		t.Fatalf("2s turn kept or 3s turn dropped: %+v", short)
	}

	longest := pickSpeakerReel([]analysistimeline.Turn{
		{Start: 0, End: 4, Speaker: "Host"},
		{Start: 100, End: 112, Speaker: "Host"},
	}, "Host", 1, nil)
	if len(longest) != 1 || longest[0].Start != 100 || longest[0].End != 108 {
		t.Fatalf("longest-first = %+v", longest)
	}

	near := pickSpeakerReel([]analysistimeline.Turn{
		{Start: 0, End: 20, Speaker: "Host"},
		{Start: 8.4, End: 30, Speaker: "Host"},
		{Start: 50, End: 80, Speaker: "Other"},
	}, "Host", 10, nil)
	if len(near) != 1 || near[0].Start != 0 || near[0].End != 8 {
		t.Fatalf("0.5s gap = %+v", near)
	}

	edge := pickSpeakerReel([]analysistimeline.Turn{
		{Start: 0, End: 8, Speaker: "Host"},
		{Start: 8.5, End: 20, Speaker: "Host"},
	}, "Host", 10, nil)
	if len(edge) != 1 || edge[0].Start != 0 {
		t.Fatalf("start within 0.5s was kept: %+v", edge)
	}

	tail := pickSpeakerReel([]analysistimeline.Turn{
		{Start: 20, End: 40, Speaker: "Host"},
		{Start: 12, End: 19.7, Speaker: "Host"},
	}, "Host", 10, nil)
	if len(tail) != 1 || tail[0].Start != 20 || tail[0].End != 28 {
		t.Fatalf("tail gap = %+v", tail)
	}

	texted := pickSpeakerReel([]analysistimeline.Turn{
		{Start: 0, End: 6, Speaker: "Host"},
	}, "Host", 1, []captions.Cue{
		{Start: 0, End: 1, Text: "no"},
		{Start: 2, End: 4, Text: " yes "},
	})
	if len(texted) != 1 || texted[0].Text != "yes" || texted[0].End-texted[0].Start != 6 {
		t.Fatalf("text = %+v", texted)
	}
}

// snippetsCloserThanGap is the test's own check, not the picker helper.
func snippetsCloserThanGap(a, b speakerReelSnippet) bool {
	lo, hi := a, b
	if hi.Start < lo.Start {
		lo, hi = hi, lo
	}
	if hi.Start < lo.End {
		return true
	}
	return hi.Start-lo.End < 0.5
}
