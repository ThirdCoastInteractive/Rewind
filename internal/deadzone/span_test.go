package deadzone

import (
	"encoding/json"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/transcription"
)

func TestGridSkipsIntroSamples(t *testing.T) {
	zones := []Span{{Start: 0, End: 32}}
	if got := NextGridOutside(0, 100, 5, 0, zones); got != 7 {
		t.Fatalf("first sample outside 0:32 is index 7, got %d", got)
	}
	if got := NextGridOutside(0, 100, 5, 0, nil); got != 0 {
		t.Fatalf("empty zones stay at 0, got %d", got)
	}
	if got := NextGridOutside(0, 30, 5, 0, []Span{{Start: 0, End: 100}}); got != 6 {
		t.Fatalf("fully covered grid advances to %d", got)
	}
	times := []float64{0, 5, 35, 40}
	kept := IndexesOutside(times, zones)
	if len(kept) != 2 || kept[0] != 2 || kept[1] != 3 {
		t.Fatalf("kept indexes %v", kept)
	}
}

func TestParseClockAndClip(t *testing.T) {
	got, err := ParseClock("32:15")
	if err != nil || got != 1935 {
		t.Fatalf("32:15 = %v err=%v", got, err)
	}
	if Clock(1935) != "32:15" || Clock(0) != "0:00" || Clock(3600) != "1:00:00" {
		t.Fatalf("clock render 32:15=%s 0=%s hour=%s", Clock(1935), Clock(0), Clock(3600))
	}
	start, end, ok := ClipSpan(0, 100, []Span{{Start: 0, End: 32}})
	if !ok || start != 32 || end != 100 {
		t.Fatalf("prefix clip %v-%v ok=%v", start, end, ok)
	}
	if _, _, ok = ClipSpan(10, 20, []Span{{Start: 0, End: 32}}); ok {
		t.Fatal("span inside the zone should drop")
	}
	start, end, ok = ClipSpan(20, 50, []Span{{Start: 0, End: 32}})
	if !ok || start != 32 || end != 50 {
		t.Fatalf("straddle clip %v-%v ok=%v", start, end, ok)
	}
	start, end, ok = ClipSpan(0, 100, []Span{{Start: 40, End: 60}})
	if !ok || start != 0 || end != 40 {
		t.Fatalf("middle clip kept %v-%v", start, end)
	}
}

func TestClipCueDropsIntro(t *testing.T) {
	raw := []byte(`[
		{"start":10,"end":12,"text":"music","words":[{"start":10,"end":12,"w":"music"}]},
		{"start":1930,"end":1940,"text":"still later","words":[{"start":1930,"end":1934,"w":"still"},{"start":1936,"end":1940,"w":"later"}]},
		{"start":2000,"end":2004,"text":"hello there","words":[{"start":2000,"end":2002,"w":"hello"},{"start":2002,"end":2004,"w":"there"}]}
	]`)
	kept, removed, err := ClipCueJSON(raw, []Span{{Start: 0, End: 1935}})
	if err != nil {
		t.Fatal(err)
	}
	if removed != 1 {
		t.Fatalf("removed %d", removed)
	}
	var cues []map[string]any
	if err = json.Unmarshal(kept, &cues); err != nil {
		t.Fatal(err)
	}
	if len(cues) != 2 {
		t.Fatalf("kept %#v", cues)
	}
	if cues[0]["text"] != "later" || cues[1]["text"] != "hello there" {
		t.Fatalf("texts %#v", cues)
	}
}

func TestNextSliceStartsAtZoneEnd(t *testing.T) {
	start, end, ok := transcription.NextSlice([][2]float64{{0, 1935}}, 8*3600, transcription.SliceSeconds)
	if !ok || start != 1935 || end != 1935+transcription.SliceSeconds {
		t.Fatalf("next slice %v-%v ok=%v", start, end, ok)
	}
}

func TestCoverageAfterTrimKeepsFinishedFile(t *testing.T) {
	cues := []byte(`[{"start":0,"end":30,"text":"music"},{"start":30,"end":99,"text":"show"}]`)
	raw, err := CoverageAfterTrim(nil, cues, 99, 100, Span{Start: 0, End: 30})
	if err != nil {
		t.Fatal(err)
	}
	ranges, err := ParseCoverage(raw)
	if err != nil || len(ranges) != 1 || ranges[0] != [2]float64{0, 100} {
		t.Fatalf("coverage %s", raw)
	}
}

func TestAbsorbTouchingZones(t *testing.T) {
	first := pgtype.UUID{Valid: true}
	first.Bytes[0] = 1
	second := pgtype.UUID{Valid: true}
	second.Bytes[0] = 2
	rows := []*db.VideoProcessingDeadzone{
		{ID: first, StartSeconds: 0, EndSeconds: 100},
		{ID: second, StartSeconds: 200, EndSeconds: 220},
	}
	merged, keep, drop := absorbZones(rows, 100.04, 150)
	if merged.Start != 0 || merged.End != 150 || keep == nil || keep.ID != first || len(drop) != 0 {
		t.Fatalf("merged %#v keep %#v drop %v", merged, keep, drop)
	}
	merged, keep, drop = absorbZones(rows, 90, 210)
	if merged.Start != 0 || merged.End != 220 || keep.ID != first || len(drop) != 1 || drop[0] != second {
		t.Fatalf("joined absorb %#v keep %#v drop %v", merged, keep, drop)
	}
}
