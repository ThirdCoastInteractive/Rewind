package transcription

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"unicode/utf8"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestMergeRangeUsesAbsoluteTimeAndPreservesOtherRanges(t *testing.T) {
	old := []captions.Cue{{Start: 10, End: 12, Text: "keep"}, {Start: 101, End: 104, Text: "replace"}}
	got := MergeRange(old, []captions.Cue{{Start: 1, End: 4, Text: "new"}}, 100, 110)
	if len(got) != 2 || got[0].Text != "keep" || got[1].Start != 101 || got[1].Text != "new" {
		t.Fatalf("bad merge: %+v", got)
	}
}

func TestIncludeCoveredWordsWaitsForContiguousAudio(t *testing.T) {
	word := captions.Word{Start: 30.1, End: 30.4, Text: "yes"}
	cues := []captions.Cue{
		{Start: 29.9, End: 30, Words: []captions.Word{word}, Text: "yes"},
		{Start: 31, End: 32, Words: []captions.Word{{Start: 30.95, End: 31.5, Text: "ok"}}, Text: "ok"},
		{Start: 33, End: 34, Words: []captions.Word{{Start: 56, End: 57, Text: "far"}}, Text: "far"},
	}
	includeCoveredWords(cues, [][2]float64{{0, 30}, {30.5, 60}})
	if cues[0].End != 30 || cues[1].Start != 30.95 || cues[2].End != 34 {
		t.Fatalf("invalid cue bounds: %+v", cues)
	}
	includeCoveredWords(cues, [][2]float64{{0, 60}})
	if cues[0].End != word.End || cues[0].Words[0] != word || cues[0].Text != word.Text {
		t.Fatalf("lost cross-slice timing: %+v", cues[0])
	}
}

func TestNextSliceWalksGaps(t *testing.T) {
	start, end, ok := NextSlice(nil, 28505, SliceSeconds)
	if !ok || start != 0 || end != SliceSeconds {
		t.Fatalf("first slice: %v %v %v", start, end, ok)
	}
	start, end, ok = NextSlice([][2]float64{{0, SliceSeconds}}, 28505, SliceSeconds)
	if !ok || start != SliceSeconds || end != 2*SliceSeconds {
		t.Fatalf("second slice: %v %v %v", start, end, ok)
	}
	start, end, ok = NextSlice([][2]float64{{0, 100}, {5000, 6000}}, 7000, SliceSeconds)
	if !ok || start != 100 || end != 100+SliceSeconds {
		t.Fatalf("middle gap: %v %v %v", start, end, ok)
	}
	start, end, ok = NextSlice([][2]float64{{0, 28415}}, 28505, SliceSeconds)
	if !ok || start != 28415 || end != 28505 {
		t.Fatalf("tail: %v %v %v", start, end, ok)
	}
	if _, _, ok = NextSlice([][2]float64{{0, 28505}}, 28505, SliceSeconds); ok {
		t.Fatal("covered file still produced a slice")
	}
	if _, _, ok = NextSlice([][2]float64{{100, 50}, {0, 1200}}, 1200, SliceSeconds); ok {
		t.Fatal("unsorted overlap still produced a slice")
	}
}

func TestPlanCaptionWork(t *testing.T) {
	short, err := PlanCaptionWork(false, nil, LongFileSeconds)
	if err != nil || short.Mode != CaptionFull {
		t.Fatalf("short: %+v %v", short, err)
	}
	complete, err := PlanCaptionWork(true, nil, 28505)
	if err != nil || complete.Mode != CaptionDone {
		t.Fatalf("complete transcript: %+v %v", complete, err)
	}
	first, err := PlanCaptionWork(false, nil, 28505)
	if err != nil || first.Mode != CaptionSlice || first.Start != 0 || first.End != SliceSeconds || !first.Yield {
		t.Fatalf("first long slice: %+v %v", first, err)
	}
	covered, err := PlanCaptionWork(true, []byte(`[[0,28505]]`), 28505)
	if err != nil || covered.Mode != CaptionDone {
		t.Fatalf("covered: %+v %v", covered, err)
	}
	if _, err = PlanCaptionWork(true, []byte(`{`), 28505); err == nil {
		t.Fatal("bad coverage was accepted")
	}
}

func TestContinuePartialExtendsPastTheLastCue(t *testing.T) {
	old := &db.VideoTranscript{
		Text: "hello",
		Cues: []byte(`[{"start":0,"end":2399.8,"text":"hello"}]`),
	}
	cues, ranges, ok := continuePartial(old, 2399.76, 2699.76)
	if !ok || len(cues) != 1 || len(ranges) != 1 || ranges[0][0] != 0 || ranges[0][1] != 2399.8 {
		t.Fatalf("continue: ok=%v cues=%+v ranges=%v", ok, cues, ranges)
	}
	if _, _, ok = continuePartial(old, 100, 400); ok {
		t.Fatal("a window inside the transcript must stay")
	}
	if _, _, ok = continuePartial(old, 2699.76, 2999.76); ok {
		t.Fatal("a slice that starts after a gap must stay")
	}
	if _, _, ok = continuePartial(old, 2399.8, 2400); ok {
		t.Fatal("a slice that does not extend past the last cue must stay")
	}
	covered := &db.VideoTranscript{Text: "hello", Cues: old.Cues, Coverage: []byte(`[[0,2399.8]]`)}
	if _, _, ok = continuePartial(covered, 2399.8, 2699.8); ok {
		t.Fatal("stored coverage uses the normal slice path")
	}
}

func TestPartialBaseReplacesSilencePlaceholder(t *testing.T) {
	placeholder := &db.VideoTranscript{Text: "[no audio]", Cues: []byte(`[{"start":0,"end":1200,"text":"[no audio]"}]`)}
	cues, ranges, replace, err := partialBase(placeholder)
	if err != nil || !replace || len(cues) != 0 || len(ranges) != 0 {
		t.Fatalf("placeholder: cues=%+v ranges=%+v replace=%v err=%v", cues, ranges, replace, err)
	}
	real := &db.VideoTranscript{Text: "hello", Cues: []byte(`[{"start":0,"end":2,"text":"hello"}]`)}
	if _, _, replace, err = partialBase(real); err != nil || replace {
		t.Fatalf("complete speech should stay: replace=%v err=%v", replace, err)
	}
}

func TestSliceLeadInAndCoveredLabel(t *testing.T) {
	if SliceSeconds != 300 {
		t.Fatalf("SliceSeconds = %v, want 300", SliceSeconds)
	}
	if LeadIn(0) != 0 || LeadIn(-4) != 0 {
		t.Fatalf("lead-in at start: %v %v", LeadIn(0), LeadIn(-4))
	}
	if LeadIn(300) != 15 {
		t.Fatalf("LeadIn(300) = %v", LeadIn(300))
	}

	if got := ContiguousCovered([][2]float64{{0, 80}}, 0); got != 0 {
		t.Fatalf("nonpositive duration: %v", got)
	}
	if got := ContiguousCovered([][2]float64{{0, 80}}, -1); got != 0 {
		t.Fatalf("negative duration: %v", got)
	}
	if got := ContiguousCovered(nil, 485); got != 0 {
		t.Fatalf("empty coverage: %v", got)
	}
	if got := ContiguousCovered([][2]float64{{40, 100}, {0, 40}}, 485); got != 100 {
		t.Fatalf("merged coverage: %v", got)
	}
	if got := ContiguousCovered([][2]float64{{0, 40}, {41, 100}}, 485); got != 100 {
		t.Fatalf("one second gap: %v", got)
	}
	if got := ContiguousCovered([][2]float64{{0, 40}, {42, 400}}, 485); got != 40 {
		t.Fatalf("gap stops coverage: %v", got)
	}
	if got := ContiguousCovered([][2]float64{{0, 500}}, 485); got != 485 {
		t.Fatalf("capped: %v", got)
	}
	if got := ContiguousCovered([][2]float64{{10, 100}}, 485); got != 0 {
		t.Fatalf("late start: %v", got)
	}

	if got := CoveredLabel(40, 485); got != "0:40 / 8:05" {
		t.Fatalf("label: %q", got)
	}
	if got := FormatClock(8*3600 + 5*60 + 48); got != "8:05:48" {
		t.Fatalf("hour clock: %q", got)
	}
	if got := FormatClock(3600); got != "1:00:00" {
		t.Fatalf("one hour: %q", got)
	}
	if got := FormatClock(3599); got != "59:59" {
		t.Fatalf("under an hour: %q", got)
	}
	if got := FormatClock(40.5); got != "0:41" {
		t.Fatalf("round: %q", got)
	}
	if got := FormatClock(-0.6); got != "0:00" {
		t.Fatalf("negative: %q", got)
	}
}

func TestTrimToSpanDropsLeadIn(t *testing.T) {
	start := 300.0
	end := start + SliceSeconds
	cues := []captions.Cue{
		{Start: start - LeadInSeconds, End: start - 1, Text: "lead-in"},
		{Start: start + 2, End: start + 6, Text: "kept"},
		{Start: end, End: end + 3, Text: "next span"},
	}
	got := TrimToSpan(cues, start, end)
	if len(got) != 1 || got[0].Text != "kept" {
		t.Fatalf("trim: %+v", got)
	}
	if empty := TrimToSpan(cues[:1], start, end); len(empty) != 0 {
		t.Fatalf("lead-in only should be an empty span: %+v", empty)
	}
}

func TestSpanCuesKeepsSpanRelativeTimes(t *testing.T) {
	const (
		spanStart  = 300.0
		spanEnd    = 600.0
		audioStart = 285.0
	)
	relative := []captions.Cue{
		{Start: 1, End: 8, Text: "lead-in"},
		{Start: 14, End: 22, Text: "straddle"},
		{Start: 20, End: 28, Text: "kept"},
		{Start: 315, End: 320, Text: "after"},
	}
	got := SpanCues(relative, audioStart, spanStart, spanEnd)
	if len(got) != 2 || got[0].Text != "straddle" || got[1].Text != "kept" {
		t.Fatalf("kept: %+v", got)
	}
	if got[0].Start != -1 || got[0].End != 7 {
		t.Fatalf("straddle shift: %+v", got[0])
	}
	if got[1].Start != 5 || got[1].End != 13 {
		t.Fatalf("kept shift: %+v", got[1])
	}
	if relative[1].Start != 14 || relative[2].End != 28 {
		t.Fatalf("input mutated: %+v", relative)
	}
	if empty := SpanCues(relative[:1], audioStart, spanStart, spanEnd); len(empty) != 0 {
		t.Fatalf("lead-in only: %+v", empty)
	}
	zero := SpanCues([]captions.Cue{{Start: 4, End: 9, Text: "open"}}, 0, 0, SliceSeconds)
	if len(zero) != 1 || zero[0].Start != 4 || zero[0].End != 9 || zero[0].Text != "open" {
		t.Fatalf("zero span: %+v", zero)
	}
	if len(SpanCues(nil, audioStart, spanStart, spanEnd)) != 0 {
		t.Fatal("nil cues should be an empty span")
	}
}

func TestSpanCuesOffsetsAndClampsWordTimes(t *testing.T) {
	relative := []captions.Cue{{
		Start: 0.2, End: 2.0, Text: "hello world",
		Words: []captions.Word{
			{Text: "hello", Start: 0.1, End: 0.7},
			{Text: "world", Start: 0.6, End: 1.4},
		},
	}}
	got := SpanCues(relative, 10, 10.5, 12)
	if len(got) != 1 || len(got[0].Words) != 2 {
		t.Fatalf("SpanCues = %#v", got)
	}
	first, second := got[0].Words[0], got[0].Words[1]
	if first.Start < 0 || first.Start > 0.0001 || first.End < 0.1999 || first.End > 0.2001 || second.Start < 0.1999 || second.Start > 0.2001 || second.End < 0.8999 || second.End > 0.9001 {
		t.Fatalf("word times = [%g,%g], [%g,%g]", first.Start, first.End, second.Start, second.End)
	}
	stored := MergeRange(nil, got, 10.5, 12)
	if stored[0].Words[0].Start < 10.4999 || stored[0].Words[0].Start > 10.5001 || stored[0].Words[1].End < 11.3999 || stored[0].Words[1].End > 11.4001 {
		t.Fatalf("stored word times = %#v", stored[0].Words)
	}
}

func TestSpanCuesKeepsAWordTheClampWouldDrop(t *testing.T) {
	// The cue midpoint is inside the span. The swear is spoken just before
	// the span edge. Clamping that start up and that end down used to delete
	// the word and leave it in the cue text with no time.
	const (
		audioStart = 10.0
		spanStart  = 10.5
		spanEnd    = 12.0
	)
	stored := storeSpanWords([]captions.Cue{{
		Start: 0.2, End: 2.0, Text: "fuck hello",
		Words: []captions.Word{
			{Text: "fuck", Start: 0.0, End: 0.3},
			{Text: "hello", Start: 0.6, End: 1.4},
		},
	}}, audioStart, spanStart, spanEnd)
	if len(stored) != 1 {
		t.Fatalf("cues %#v", stored)
	}
	var fuck, hello *captions.Word
	for i := range stored[0].Words {
		switch stored[0].Words[i].Text {
		case "fuck":
			fuck = &stored[0].Words[i]
		case "hello":
			hello = &stored[0].Words[i]
		}
	}
	if fuck == nil || hello == nil {
		t.Fatalf("words %#v", stored[0].Words)
	}
	if math.Abs(fuck.Start-10) > 0.001 || math.Abs(fuck.End-10.3) > 0.001 {
		t.Fatalf("fuck time %g-%g", fuck.Start, fuck.End)
	}
	if !(hello.End > hello.Start) {
		t.Fatalf("hello %g-%g", hello.Start, hello.End)
	}
}

func TestPromptTailClosingCue(t *testing.T) {
	cues := []captions.Cue{
		{Start: 100, End: 290, Text: "  closes the span  "},
		{Start: 200, End: 250, Text: "earlier end"},
		{Start: 280, End: 310, Text: "crosses the boundary"},
	}
	if got := PromptTail(cues, 300); got != "closes the span" {
		t.Fatalf("closing cue: %q", got)
	}
	if got := PromptTail(cues, 100); got != "" {
		t.Fatalf("nothing ends by the span: %q", got)
	}
	exact := []captions.Cue{{Start: 10, End: 300, Text: "on the boundary"}}
	if got := PromptTail(exact, 300); got != "on the boundary" {
		t.Fatalf("end equal to span: %q", got)
	}
	if got := PromptTail(nil, 300); got != "" {
		t.Fatalf("nil cues: %q", got)
	}
	blank := []captions.Cue{{Start: 0, End: 40, Text: "kept"}, {Start: 40, End: 50, Text: "  "}}
	if got := PromptTail(blank, 50); got != "" {
		t.Fatalf("blank closing cue: %q", got)
	}

	long := strings.Repeat("あ", 197) + "end"
	if utf8.RuneCountInString(long) != 200 {
		t.Fatalf("fixture runes: %d", utf8.RuneCountInString(long))
	}
	body := strings.Repeat("x", 40) + long
	got := PromptTail([]captions.Cue{{Start: 0, End: 100, Text: body}}, 100)
	if got != long || utf8.RuneCountInString(got) != 200 {
		t.Fatalf("trimmed tail: %q (%d runes)", got, utf8.RuneCountInString(got))
	}
}

func TestChunkedWavWordsShiftOnce(t *testing.T) {
	const (
		spanStart  = 22500.0
		spanEnd    = 22800.0
		audioStart = spanStart - LeadInSeconds
	)
	words := []captions.Word{
		{Text: "coming", Start: 22527.16 - audioStart, End: 22527.69 - audioStart},
		{Text: "around", Start: 22527.69 - audioStart, End: 22529.05 - audioStart},
		{Text: "   ", Start: 22529.05 - audioStart, End: 22529.40 - audioStart},
		{Text: "now", Start: 22529.05 - audioStart, End: 22530.40 - audioStart},
	}
	cue := captions.Cue{
		Start: 22527.16 - audioStart,
		End:   22530.76 - audioStart,
		Text:  "coming around now",
		Words: words,
	}
	stored := storeSpanWords([]captions.Cue{cue}, audioStart, spanStart, spanEnd)
	assertStoredWords(t, stored, 22527.16, 22530.76, spanStart, []captions.Word{
		{Text: "coming", Start: 22527.16, End: 22527.69},
		{Text: "around", Start: 22527.69, End: 22529.05},
		{Text: "now", Start: 22529.05, End: 22530.40},
	})
}

func TestAbsoluteWordTimesAreNotShiftedTwice(t *testing.T) {
	const (
		spanStart  = 22500.0
		spanEnd    = 22800.0
		audioStart = spanStart - LeadInSeconds
	)
	raw := []byte(`{"segments":[{"start":42.16,"end":45.76,"text":" coming around now","words":[
		{"word":" coming","start":22527.16,"end":22527.69,"probability":0.91},
		{"word":" around","start":22527.69,"end":22529.05,"probability":0.80},
		{"word":"","start":22529.20,"end":22529.40},
		{"word":" now","start":22529.05,"end":22530.40,"probability":0.70}
	]}]}`)
	cues, err := captions.ParseWhisperJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(cues) != 1 || len(cues[0].Words) != 3 || cues[0].Words[0].Start < 22527 || cues[0].Words[0].Text != "coming" {
		t.Fatalf("parse kept absolute words wrong: %#v", cues)
	}
	stored := storeSpanWords(cues, audioStart, spanStart, spanEnd)
	assertStoredWords(t, stored, 22527.16, 22530.76, spanStart, []captions.Word{
		{Text: "coming", Start: 22527.16, End: 22527.69},
		{Text: "around", Start: 22527.69, End: 22529.05},
		{Text: "now", Start: 22529.05, End: 22530.40},
	})
}

func TestStoreSliceKeepsDTWBoundaryDespiteOverlappingReportedWord(t *testing.T) {
	raw := []byte(`{"segments":[{"start":16,"end":20,"words":[
		{"word":" oh","start":16.1,"end":17.5,"t_dtw":1710},
		{"word":" fuck","start":18,"end":18.5,"t_dtw":1750},
		{"word":" yeah","start":17.8,"end":18.1,"t_dtw":1790}
	]}]}`)
	cues, err := captions.ParseWhisperJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	stored := storeSpanWords(cues, 885, 900, 1200)
	if len(stored) != 1 || len(stored[0].Words) != 3 {
		t.Fatalf("stored = %#v", stored)
	}
	word := stored[0].Words[1]
	if word.Start != 902.3 || word.End != 902.7 {
		t.Fatalf("word moved during publication: %#v", word)
	}
}

// storeSpanWords is SpanCues then the two MergeRange calls StoreSlice makes.
func storeSpanWords(relative []captions.Cue, audioStart, spanStart, spanEnd float64) []captions.Cue {
	shifted := SpanCues(relative, audioStart, spanStart, spanEnd)
	_ = MergeRange(nil, shifted, spanStart, spanEnd)
	return MergeRange(nil, shifted, spanStart, spanEnd)
}

func assertStoredWords(t *testing.T, stored []captions.Cue, cueStart, cueEnd, offset float64, want []captions.Word) {
	t.Helper()
	if len(stored) != 1 || len(stored[0].Words) != len(want) {
		t.Fatalf("stored cues = %#v", stored)
	}
	cue := stored[0]
	if cue.Start < cueStart-0.05 || cue.Start > cueStart+0.05 || cue.End < cueEnd-0.05 || cue.End > cueEnd+0.05 {
		t.Fatalf("cue bounds = %g-%g", cue.Start, cue.End)
	}
	for i, word := range cue.Words {
		if strings.TrimSpace(word.Text) == "" || word.Text != want[i].Text {
			t.Fatalf("word %d text %q", i, word.Text)
		}
		if word.End <= word.Start {
			t.Fatalf("word %d inverted %g-%g", i, word.Start, word.End)
		}
		if word.Start < cue.Start-0.25 || word.End > cue.End+0.25 {
			t.Fatalf("word %d %g-%g outside cue %g-%g", i, word.Start, word.End, cue.Start, cue.End)
		}
		// Span-relative start plus the chunk offset twice is the live 45027 shape.
		double := (want[i].Start - offset) + 2*offset
		if math.Abs(word.Start-double) < 1 {
			t.Fatalf("word %d start %g is cue-relative + 2*offset (%g)", i, word.Start, double)
		}
		if math.Abs(word.Start-want[i].Start) > 0.05 || math.Abs(word.End-want[i].End) > 0.05 {
			t.Fatalf("word %d times %g-%g want %g-%g", i, word.Start, word.End, want[i].Start, want[i].End)
		}
		if math.Abs(word.End-cue.End) < 0.02 {
			t.Fatalf("word %d end smashed to cue end %g", i, word.End)
		}
	}
}

func TestMarshalCoverageMarksSilentSpan(t *testing.T) {
	silent := marshalCoverage(nil, [][2]float64{{10, 40}})
	if string(silent) != `[[10,40,"empty"]]` {
		t.Fatalf("silent coverage = %s", silent)
	}
	speech := marshalCoverage([]captions.Cue{{Start: 10, End: 12, Text: "hi"}}, [][2]float64{{10, 40}})
	if string(speech) != `[[10,40]]` {
		t.Fatalf("speech coverage = %s", speech)
	}
	mixed := marshalCoverage([]captions.Cue{{Start: 0, End: 5, Text: "hi"}}, [][2]float64{{0, 5}, {10, 40}})
	if string(mixed) != `[[0,5],[10,40,"empty"]]` {
		t.Fatalf("mixed coverage = %s", mixed)
	}
}

func TestWhisperUntimedSpeechStillNeedsAlignmentAfterSliceStorage(t *testing.T) {
	cues, err := captions.ParseWhisperJSON([]byte(`{"segments":[
		{"text":"a missing word", "start":15, "end":17, "words":[
			{"word":"a","start":15,"end":15.2},
			{"word":"missing","start":15.3,"end":15.3},
			{"word":"word","start":16,"end":16.8}
		]}
	]}`))
	if err != nil {
		t.Fatal(err)
	}
	stored := storeSpanWords(cues, 285, 300, 600)
	raw, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	rich, err := censor.LoadRich(raw)
	if err != nil || len(rich) != 1 || rich[0].Text != "a missing word" || len(rich[0].Words) != 2 {
		t.Fatalf("stored transcript %s: %v", raw, err)
	}
	opt := censor.Options{Enabled: true, Extra: "missing"}
	if !censor.CueNeedsAlignment(rich[0], opt) {
		t.Fatalf("missing word was invisible to repair: %s", raw)
	}
}
