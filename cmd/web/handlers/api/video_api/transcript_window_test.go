package video_api

import (
	"strconv"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/cmd/web/templates/components"
	"thirdcoast.systems/rewind/internal/analysistimeline"
)

func TestTranscriptWindowPageSizeDefaultAndCap(t *testing.T) {
	cues := testTranscriptCues(250)
	page := transcriptWindow(cues, nil, 0, 0)
	if len(page.Cues) != transcriptPageSizeDefault || page.Cursor != transcriptPageSizeDefault || !page.HasMore || page.PageSize != transcriptPageSizeDefault {
		t.Fatalf("default page = %+v", page)
	}
	page = transcriptWindow(cues, nil, 0, 50)
	if len(page.Cues) != 50 || page.Cursor != 50 || !page.HasMore || page.Cues[0].Text != "0" || page.Cues[49].Text != "49" {
		t.Fatalf("page_size 50 = %+v", page)
	}
	page = transcriptWindow(cues, nil, 0, transcriptPageSizeMax)
	if len(page.Cues) != transcriptPageSizeMax || page.Cursor != transcriptPageSizeMax || !page.HasMore {
		t.Fatalf("page_size 200 = %+v", page)
	}
	page = transcriptWindow(cues, nil, 0, 10000)
	if len(page.Cues) != transcriptPageSizeMax || page.PageSize != transcriptPageSizeMax || page.Cursor != transcriptPageSizeMax {
		t.Fatalf("page_size above the cap = %+v", page)
	}
	if got := parseTranscriptPageSize(""); got != transcriptPageSizeDefault {
		t.Fatalf("missing page_size = %d", got)
	}
	if got := parseTranscriptPageSize("0"); got != transcriptPageSizeDefault {
		t.Fatalf("zero page_size = %d", got)
	}
	if got := parseTranscriptPageSize("-4"); got != transcriptPageSizeDefault {
		t.Fatalf("negative page_size = %d", got)
	}
	if got := parseTranscriptPageSize("nope"); got != transcriptPageSizeDefault {
		t.Fatalf("bad page_size = %d", got)
	}
	if got := parseTranscriptPageSize(" 40 "); got != 40 {
		t.Fatalf("trimmed page_size = %d", got)
	}
	if got := parseTranscriptPageSize("201"); got != transcriptPageSizeMax {
		t.Fatalf("capped page_size = %d", got)
	}
}

func TestTranscriptWindowTenThousandCuesStayUnderRowCap(t *testing.T) {
	if transcriptPageSizeMax != 200 {
		t.Fatalf("max page size = %d, want 200", transcriptPageSizeMax)
	}
	if transcriptCueRowsMax != 300 || transcriptPageSizeMax >= transcriptCueRowsMax {
		t.Fatalf("max page size %d must stay under cue row cap %d", transcriptPageSizeMax, transcriptCueRowsMax)
	}
	cues := testTranscriptCues(10000)
	page := transcriptWindow(cues, nil, 0, 0)
	if len(page.Cues) != 80 || page.PageSize != transcriptPageSizeDefault || page.Cursor != 80 || !page.HasMore {
		t.Fatalf("default page of 10000 cues = %+v len %d", page, len(page.Cues))
	}
	if page.Cues[0].Text != "0" || page.Cues[79].Text != "79" {
		t.Fatalf("default page bounds = %q..%q", page.Cues[0].Text, page.Cues[79].Text)
	}
	page = transcriptWindow(cues, nil, 0, 10000)
	if len(page.Cues) != 200 || page.PageSize != transcriptPageSizeMax || len(page.Cues) >= transcriptCueRowsMax {
		t.Fatalf("max page of 10000 cues = %d size %d", len(page.Cues), page.PageSize)
	}
	if got := parseTranscriptPageSize("10000"); got != 200 || got >= transcriptCueRowsMax {
		t.Fatalf("parsed oversized page_size = %d", got)
	}
	if got := clampTranscriptCueCount(10000); got != transcriptCueRowsMax {
		t.Fatalf("cue row clamp = %d", got)
	}
}

func TestTranscriptWindowCursorAndPastEnd(t *testing.T) {
	cues := testTranscriptCues(100)
	page := transcriptWindow(cues, nil, 80, 80)
	if len(page.Cues) != 20 || page.HasMore || page.Cursor != 100 || page.Cues[0].Text != "80" {
		t.Fatalf("last partial page = %+v", page)
	}
	page = transcriptWindow(cues, nil, 100, 80)
	if len(page.Cues) != 0 || page.HasMore || page.Cursor != 100 || page.Turns != nil {
		t.Fatalf("cursor at end = %+v", page)
	}
	page = transcriptWindow(cues, nil, 1000, 80)
	if len(page.Cues) != 0 || page.HasMore || page.Cursor != 1000 {
		t.Fatalf("cursor past end = %+v", page)
	}
	exact := transcriptWindow(testTranscriptCues(80), nil, 0, 80)
	if len(exact.Cues) != 80 || exact.HasMore || exact.Cursor != 80 {
		t.Fatalf("exact page should not report another page: %+v", exact)
	}
	if got := parseTranscriptCursor(""); got != 0 {
		t.Fatalf("missing cursor = %d", got)
	}
	if got := parseTranscriptCursor(" -3 "); got != 0 {
		t.Fatalf("negative cursor = %d", got)
	}
	if got := parseTranscriptCursor("nope"); got != 0 {
		t.Fatalf("bad cursor = %d", got)
	}
	if got := parseTranscriptCursor("80"); got != 80 {
		t.Fatalf("cursor = %d", got)
	}
}

func TestTranscriptWindowAroundPlayhead(t *testing.T) {
	cues := testTranscriptCues(1000)
	page := transcriptWindowAround(cues, nil, 400, 80)
	if len(page.Cues) != 80 || page.Offset != 360 || page.Cursor != 440 || !page.HasPrev || !page.HasMore {
		t.Fatalf("playhead page = offset %d cursor %d len %d prev %v more %v", page.Offset, page.Cursor, len(page.Cues), page.HasPrev, page.HasMore)
	}
	if page.Cues[0].Start > 400 || page.Cues[len(page.Cues)-1].Start < 400 {
		t.Fatalf("playhead cue missing from %v..%v", page.Cues[0].Start, page.Cues[len(page.Cues)-1].Start)
	}
	early := transcriptWindowAround(cues, nil, 0, 80)
	if early.Offset != 0 || early.HasPrev || !early.HasMore || early.Cues[0].Text != "0" {
		t.Fatalf("start window = %+v", early.Offset)
	}
	late := transcriptWindowAround(cues, nil, 5000, 80)
	if late.HasMore || late.Cues[len(late.Cues)-1].Text != "999" || !late.HasPrev {
		t.Fatalf("past-end window = offset %d cursor %d last %q more %v", late.Offset, late.Cursor, late.Cues[len(late.Cues)-1].Text, late.HasMore)
	}
	if _, ok := parseTranscriptAt(""); ok {
		t.Fatal("empty at should be absent")
	}
	if _, ok := parseTranscriptAt("-1"); ok {
		t.Fatal("negative at should be absent")
	}
	if at, ok := parseTranscriptAt("120.5"); !ok || at != 120.5 {
		t.Fatalf("at = %v %v", at, ok)
	}
}

func TestTranscriptWindowPrimarySpeakerMostOverlap(t *testing.T) {
	cues := []components.TranscriptCue{{Start: 0, End: 3, Text: "line"}}
	turns := []analysistimeline.Turn{
		{Start: 0, End: 2, Speaker: "A"},
		{Start: 0, End: 1, Speaker: "B"},
	}
	page := transcriptWindow(cues, turns, 0, 80)
	if len(page.Cues) != 1 {
		t.Fatalf("cues=%d", len(page.Cues))
	}
	cue := page.Cues[0]
	if cue.PrimarySpeaker != "A" || len(cue.AlsoSpeaking) != 1 || cue.AlsoSpeaking[0] != "B" {
		t.Fatalf("primary=%q also=%v", cue.PrimarySpeaker, cue.AlsoSpeaking)
	}
	if cues[0].PrimarySpeaker != "" || cues[0].AlsoSpeaking != nil {
		t.Fatal("input cue was mutated")
	}
	quiet := transcriptWindow([]components.TranscriptCue{{Start: 10, End: 12, Text: "quiet"}}, turns, 0, 80)
	if len(quiet.Cues) != 1 || quiet.Cues[0].PrimarySpeaker != "" || len(quiet.Cues[0].AlsoSpeaking) != 0 {
		t.Fatalf("empty primary = %+v", quiet.Cues[0])
	}
}

func TestClipTurnsToCueWindow(t *testing.T) {
	cues := []components.TranscriptCue{
		{Start: 10, End: 15, Text: "early"},
		{Start: 15, End: 20, Text: "late"},
	}
	turns := []analysistimeline.Turn{
		{Start: 0, End: 9.9, Speaker: "ended-before"},
		{Start: 0, End: 10, Speaker: "ends-at-start"},
		{Start: 9, End: 10.1, Speaker: "overlap-start"},
		{Start: 12, End: 13, Speaker: "inside"},
		{Start: 19.9, End: 25, Speaker: "overlap-end"},
		{Start: 20, End: 25, Speaker: "starts-at-end"},
		{Start: 20.1, End: 30, Speaker: "starts-after"},
	}
	page := transcriptWindow(cues, turns, 0, 80)
	if page.Start != 10 || page.End != 20 {
		t.Fatalf("window = %v..%v", page.Start, page.End)
	}
	got := turnSpeakers(page.Turns)
	want := "overlap-start,inside,overlap-end"
	if got != want {
		t.Fatalf("turns = %s, want %s", got, want)
	}
	if len(turns) != 7 {
		t.Fatalf("input turns were mutated: %d", len(turns))
	}

	direct := clipTurnsToWindow(turns, 10, 20)
	if turnSpeakers(direct) != want {
		t.Fatalf("direct clip = %s", turnSpeakers(direct))
	}
	if clipTurnsToWindow(turns, 5, 5) != nil {
		t.Fatal("empty window kept turns")
	}
}

func TestTranscriptWindowClipsTurnsToEachPage(t *testing.T) {
	cues := []components.TranscriptCue{
		{Start: 0, End: 1, Text: "a"},
		{Start: 100, End: 101, Text: "b"},
	}
	turns := []analysistimeline.Turn{
		{Start: 0, End: 1, Speaker: "early"},
		{Start: 100, End: 101, Speaker: "late"},
	}
	first := transcriptWindow(cues, turns, 0, 1)
	if len(first.Cues) != 1 || first.Cursor != 1 || !first.HasMore || turnSpeakers(first.Turns) != "early" {
		t.Fatalf("first page = %+v turns %s", first, turnSpeakers(first.Turns))
	}
	second := transcriptWindow(cues, turns, first.Cursor, 1)
	if len(second.Cues) != 1 || second.HasMore || second.Cursor != 2 || turnSpeakers(second.Turns) != "late" {
		t.Fatalf("second page = %+v turns %s", second, turnSpeakers(second.Turns))
	}
}

func testTranscriptCues(n int) []components.TranscriptCue {
	cues := make([]components.TranscriptCue, n)
	for i := range cues {
		start := float64(i)
		cues[i] = components.TranscriptCue{Start: start, End: start + 0.5, Text: strconv.Itoa(i)}
	}
	return cues
}

func turnSpeakers(turns []analysistimeline.Turn) string {
	names := make([]string, len(turns))
	for i, turn := range turns {
		names[i] = turn.Speaker
	}
	return strings.Join(names, ",")
}
