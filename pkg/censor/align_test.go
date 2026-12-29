package censor

import (
	"math"
	"testing"

	"thirdcoast.systems/rewind/pkg/captions"
)

func TestLoadRichKeepsWordTimes(t *testing.T) {
	raw := []byte(`[{"start":1,"end":5,"text":"aa fuck bb","words":[{"text":"fuck","start":2.5,"end":2.8}]}]`)
	cues, err := LoadRich(raw)
	if err != nil || len(cues) != 1 || len(cues[0].Words) != 1 || cues[0].Words[0].Start == nil || *cues[0].Words[0].Start != 2.5 {
		t.Fatalf("cues %#v %v", cues, err)
	}
	wrapped, err := LoadRich([]byte(`{"cues":[{"start":1,"end":2,"text":"shit","words":[{"word":"shit","start":1,"end":1.4}]}]}`))
	if err != nil || len(wrapped) != 1 || wrapped[0].Words[0].Word != "shit" {
		t.Fatalf("wrapped %#v %v", wrapped, err)
	}
}

func TestStoredWordWithinMaxDurationIsAligned(t *testing.T) {
	start, end := 8381.45, 8382.9
	cue := RichCue{Start: 8380, End: 8384, Text: "Holy shit!", Words: []RichWord{
		{Text: "Holy", Start: f64p(8380), End: f64p(8381.45)},
		{Text: "shit!", Start: &start, End: &end},
	}}
	hits := WordHits([]RichCue{cue}, on())
	if len(hits) != 1 || !hits[0].Aligned || hits[0].Start != start || hits[0].End != end {
		t.Fatalf("stored 1.45s word was not used: %+v", hits)
	}
	if indexes := LongCensorWords(cue, on()); len(indexes) != 0 {
		t.Fatalf("usable stored time was sent for measurement: %v", indexes)
	}
}

func TestOversizedWordEstimateIsEligibleForSourceMeasurement(t *testing.T) {
	start, end := 1.0, 4.5
	cue := RichCue{Start: 1, End: 5, Text: "fuck", Words: []RichWord{{Text: "fuck", Start: &start, End: &end}}}
	if hits := WordHits([]RichCue{cue}, on()); len(hits) != 1 || hits[0].Aligned {
		t.Fatalf("invalid estimate used for censoring: %+v", hits)
	}
	if indexes := LongCensorWords(cue, on()); len(indexes) != 1 || indexes[0] != 0 {
		t.Fatalf("invalid estimate skipped measurement: %v", indexes)
	}
}

func TestWordAtSourceTBeepsAtExportOffset(t *testing.T) {
	o := on()
	o.PadMS = 60
	const (
		T    = 10.0
		tend = 10.4
		S    = 8.0
		E    = 2.0
		dur  = 5.0
	)
	pad := o.PadMS / 1000
	fuckS, fuckE := T, tend
	outS, outE := 30.0, 30.2
	cues := []RichCue{{
		Start: 0, End: 40, Text: "aa fuck bb shit",
		Words: []RichWord{
			{Text: "aa", Start: f64p(9), End: f64p(9.2)},
			{Text: "fuck", Start: &fuckS, End: &fuckE},
			{Text: "shit", Start: &outS, End: &outE},
		},
	}}
	placed := Place(WordHits(cues, o), []Cut{{
		SegmentID: "seg", SourceStart: S, ExportStart: E, Duration: dur,
	}}, pad)
	var beep *Beep
	for i := range placed {
		if placed[i].Word == "shit" {
			t.Fatal("word outside the segment was beeped")
		}
		if placed[i].Word == "fuck" {
			beep = &placed[i]
		}
	}
	if beep == nil || beep.Partial {
		t.Fatalf("missing beep %#v", placed)
	}
	if math.Abs(beep.WordStart-(E+(T-S))) > 1e-6 || math.Abs(beep.WordEnd-(E+(tend-S))) > 1e-6 {
		t.Fatalf("word timeline %#v", beep)
	}
	if math.Abs(beep.Start-(E+(T-S)-pad)) > 1e-6 || math.Abs(beep.End-(E+(tend-S)+pad)) > 1e-6 {
		t.Fatalf("beep %#v", beep)
	}
	if math.Abs(beep.Delta-(-pad)) > 1e-6 {
		t.Fatalf("delta %v", beep.Delta)
	}
}

func TestStoredFlaggedWordsUseOnlyTheirWordTimes(t *testing.T) {
	o := on()
	words := []string{"ass", "shit", "fucking", "cum", "tits", "badass", "shitty", "retards", "455"}
	cues := make([]RichCue, 0, len(words))
	for i, text := range words {
		start := float64(i + 1)
		end := start + 0.2
		cues = append(cues, RichCue{
			Start: start - 0.5, End: end + 0.5,
			Text: "clean " + text + " words",
			Words: []RichWord{
				{Text: "clean", Start: f64p(start - 0.3), End: f64p(start - 0.2)},
				{Text: text, Start: &start, End: &end},
				{Text: "words", Start: f64p(end + 0.2), End: f64p(end + 0.4)},
			},
		})
	}
	hits := WordHits(cues, o)
	if len(hits) != 8 {
		t.Fatalf("expected eight listed words, got %#v", hits)
	}
	for _, hit := range hits {
		if !hit.Aligned || math.Abs((hit.End-hit.Start)-0.2) > 1e-9 {
			t.Fatalf("hit did not keep its stored word interval: %#v", hit)
		}
	}
	placed := Place(hits, []Cut{{SourceStart: 0, ExportStart: 0, Duration: 20}}, o.PadMS/1000)
	if len(placed) != 8 {
		t.Fatalf("expected eight word intervals, got %#v", placed)
	}
	for _, beep := range placed {
		if math.Abs(beep.Start-(beep.WordStart-o.PadMS/1000)) > 1e-6 || math.Abs(beep.End-(beep.WordEnd+o.PadMS/1000)) > 1e-6 {
			t.Fatalf("cue edge clipped requested padding: %#v", beep)
		}
	}
}

func TestNumericTokenDoesNotBecomeLeetspeakWord(t *testing.T) {
	if hits := WordHits([]RichCue{{Start: 0, End: 1, Text: "455"}}, on()); len(hits) != 0 {
		t.Fatalf("numeric token matched: %#v", hits)
	}
	if hits := Find([]captions.Cue{{Start: 0, End: 1, Text: "455"}}, on()); len(hits) != 0 {
		t.Fatalf("numeric cue matched: %#v", hits)
	}
}

func TestWordPadIsClampedToCutNotCue(t *testing.T) {
	o := on()
	start, end := 1.02, 1.12
	hits := WordHits([]RichCue{{
		Start: 1, End: 2, Text: "shit",
		Words: []RichWord{{Text: "shit", Start: &start, End: &end}},
	}}, o)
	placed := Place(hits, []Cut{{SourceStart: 0, ExportStart: 0, Duration: 10}}, 0.05)
	if len(placed) != 1 || math.Abs(placed[0].Start-0.97) > 1e-9 || math.Abs(placed[0].End-1.17) > 1e-9 {
		t.Fatalf("cue edge clipped requested padding: %#v", placed)
	}
}

func TestWordPadRemainsClampedToAudibleCut(t *testing.T) {
	start, end := 1.02, 1.12
	hits := WordHits([]RichCue{{
		Start: 1, End: 2, Text: "shit",
		Words: []RichWord{{Text: "shit", Start: &start, End: &end}},
	}}, on())
	placed := Place(hits, []Cut{{SourceStart: 1.03, ExportStart: 2, Duration: 1}}, 0.05)
	if len(placed) != 1 || math.Abs(placed[0].Start-2) > 1e-9 || math.Abs(placed[0].End-2.14) > 1e-9 {
		t.Fatalf("padding escaped audible cut: %#v", placed)
	}
}

func TestSnapshotCensorIntervalKeepsPadAtCueEnd(t *testing.T) {
	// Export row eecf010f:fuck? starts at 923.046667 and ends at 923.486667.
	// Its word ends at 923.486667, so the stored cue end truncated the requested
	// trailing 60ms even though the resolved segment continues past the word.
	const (
		cueStart  = 23687.20
		cueEnd    = 23687.72
		wordStart = 23687.34
		wordEnd   = 23687.72
	)
	o := on()
	start, end := wordStart, wordEnd
	hits := WordHits([]RichCue{{
		Start: cueStart, End: cueEnd, Text: "what the fuck",
		Words: []RichWord{{Text: "fuck", Start: &start, End: &end}},
	}}, o)
	placed := Place(hits, []Cut{{SourceStart: 23598.366666, ExportStart: 834.133333, Duration: 139.9}}, 0.06)
	if len(placed) != 1 {
		t.Fatalf("expected snapshot word beep, got %#v", placed)
	}
	beep := placed[0]
	if math.Abs(beep.Start-923.046667) > 1e-6 || math.Abs(beep.End-923.546667) > 1e-6 {
		t.Fatalf("snapshot cue edge truncated the beep: %#v", beep)
	}
}

func TestTimedBigAssUsesTheCompoundTime(t *testing.T) {
	o := on()
	start, end := 26656.66, 26657.33
	hits := WordHits([]RichCue{{
		Start: 26656.09, End: 26660.68,
		Text:  "nice big-ass game",
		Words: []RichWord{{Text: "big-ass", Start: &start, End: &end}},
	}}, o)
	if len(hits) != 1 || !hits[0].Aligned || hits[0].Word != "big-ass" || hits[0].Start != start || hits[0].End != end {
		t.Fatalf("%#v", hits)
	}
}

func TestUntimedBigAssStaysUnaligned(t *testing.T) {
	hits := WordHits([]RichCue{{
		Start: 1, End: 2, Text: "big-ass",
		Words: []RichWord{{Text: "big-ass"}},
	}}, on())
	if len(hits) != 1 || hits[0].Aligned || hits[0].Word != "ass" {
		t.Fatalf("%#v", hits)
	}
}

func TestWordListAndTranscriptShareHyphenMatching(t *testing.T) {
	o := on()
	start, end := 1.2, 1.4
	cue := RichCue{Start: 1, End: 2, Text: "ass-hole", Words: []RichWord{{Text: "ass-hole", Start: &start, End: &end}}}
	hits := WordHits([]RichCue{cue}, o)
	if len(hits) != 1 || hits[0].Word != "ass-hole" || !hits[0].Aligned {
		t.Fatalf("hyphenated transcript and word list diverged: %#v", hits)
	}
}

func TestEmptyAllowlistDoesNotDisableCensoring(t *testing.T) {
	o := on()
	o.Allow = ""
	if hits := WordHits([]RichCue{{Start: 0, End: 1, Text: "shit"}}, o); len(hits) != 1 {
		t.Fatalf("empty allowlist should allow nothing, got %#v", hits)
	}
	o.Allow = "shit"
	if hits := WordHits([]RichCue{{Start: 0, End: 1, Text: "shit"}}, o); len(hits) != 0 {
		t.Fatalf("explicit allowlist did not allow shit: %#v", hits)
	}
}

func TestUnalignedWordInsideCutHasNoAudioInterval(t *testing.T) {
	o := on()
	cues := []RichCue{{
		Start: 9, End: 11, Text: "you stupid fucking bitch",
	}, {
		Start: 30, End: 32, Text: "shit happens",
	}}
	hits := WordHits(cues, o)
	if len(hits) < 2 {
		t.Fatalf("hits %#v", hits)
	}
	for _, hit := range hits {
		if hit.Aligned {
			t.Fatalf("aligned %#v", hit)
		}
	}
	placed := Place(hits, []Cut{{
		SegmentID: "seg", SourceStart: 8, ExportStart: 2, Duration: 5,
	}}, 0.06)
	if len(placed) != 0 {
		t.Fatalf("invented an audio interval: %#v", placed)
	}
}

func TestUntimedCueCrossingCutHasNoAudioInterval(t *testing.T) {
	o := on()
	hits := WordHits([]RichCue{{Start: 7.5, End: 9, Text: "fuck you"}}, o)
	if len(hits) != 1 || hits[0].Aligned || hits[0].Word != "fuck" {
		t.Fatalf("%#v", hits)
	}
	placed := Place(hits, []Cut{{
		SegmentID: "seg", VideoID: "vid", SourceStart: 8, ExportStart: 2, Duration: 5,
	}}, 0.06)
	if len(placed) != 0 {
		t.Fatalf("invented an audio interval: %#v", placed)
	}
}

func TestOneWordCueWithoutTimesIsUnaligned(t *testing.T) {
	o := on()
	cue := RichCue{Start: 10, End: 10.4, Text: "fuck"}
	only := textOnlyHits(cue, newMatcher(o))
	if len(only) != 1 || only[0].Aligned || only[0].Word != "fuck" || only[0].Start != 0 || only[0].End != 0 {
		t.Fatalf("textOnly %#v", only)
	}
	hits := WordHits([]RichCue{cue}, o)
	if len(hits) != 1 || hits[0].Aligned || hits[0].Word != "fuck" {
		t.Fatalf("WordHits %#v", hits)
	}
	placed := Place(hits, []Cut{{SourceStart: 8, ExportStart: 2, Duration: 5}}, 0)
	if len(placed) != 0 {
		t.Fatalf("placed %#v", placed)
	}
	wordS, wordE := 10.1, 10.3
	timed := WordHits([]RichCue{{
		Start: 10, End: 10.4, Text: "fuck",
		Words: []RichWord{{Text: "fuck", Start: &wordS, End: &wordE}},
	}}, o)
	if len(timed) != 1 || !timed[0].Aligned || timed[0].Start != wordS || timed[0].End != wordE {
		t.Fatalf("timed %#v", timed)
	}
}

func TestWordFarFromCueIsUnaligned(t *testing.T) {
	const cueStart, cueEnd = 22527.16, 22530.76
	blank := RichWord{Text: "", Start: f64p(45027.16), End: f64p(22530.76)}
	if WordValid(blank, cueStart, cueEnd) {
		t.Fatal("blank word was valid")
	}
	hits := WordHits([]RichCue{{
		Start: cueStart, End: cueEnd, Text: "fuck",
		Words: []RichWord{blank},
	}}, on())
	if len(hits) != 1 || hits[0].Aligned || hits[0].Word != "fuck" || hits[0].Start != 0 || hits[0].End != 0 {
		t.Fatalf("%#v", hits)
	}
	timed := RichWord{Text: "fuck", Start: f64p(45027.16), End: f64p(22530.76)}
	if WordValid(timed, cueStart, cueEnd) {
		t.Fatal("far word was valid")
	}
	hits = WordHits([]RichCue{{
		Start: cueStart, End: cueEnd, Text: "fuck",
		Words: []RichWord{timed},
	}}, on())
	if len(hits) != 1 || hits[0].Aligned || hits[0].Start != 0 || hits[0].End != 0 {
		t.Fatalf("timed %#v", hits)
	}
	placed := Place(hits, []Cut{{SourceStart: cueStart, ExportStart: 0, Duration: cueEnd - cueStart}}, 0)
	if len(placed) != 0 {
		t.Fatalf("cue span %#v", placed)
	}
}

func TestPlaybackTargetsOnlyMatchedTokens(t *testing.T) {
	cues, err := LoadRich([]byte(`[{"start":0,"end":3,"text":"fuck hey shit fuck","words":[{"text":"fuck","start":0.1,"end":0.6},{"text":"hey","start":0.2,"end":0.4},{"text":"shit","start":1,"end":1.4},{"text":"fuck","start":2,"end":2.3,"source_measured":true}]}]`))
	if err != nil {
		t.Fatal(err)
	}
	indexes := PlaybackCensorWords(cues[0], Options{Enabled: true, Extra: "fuck", Allow: "shit"})
	if len(indexes) != 1 || indexes[0] != 0 {
		t.Fatalf("targets %v", indexes)
	}
}

func TestWordValidBounds(t *testing.T) {
	const cueStart, cueEnd = 10.0, 12.0
	if !WordValid(RichWord{Text: "fuck", Start: f64p(10), End: f64p(10.4)}, cueStart, cueEnd) {
		t.Fatal("inside word")
	}
	if !WordValid(RichWord{Word: "fuck", Start: f64p(9.4), End: f64p(10.2)}, cueStart, cueEnd) {
		t.Fatal("stored time before the cue")
	}
	if !WordValid(RichWord{Text: "fuck", Start: f64p(12), End: f64p(12.6)}, cueStart, cueEnd) {
		t.Fatal("stored time after the cue")
	}
	if !WordValid(RichWord{Text: "fuck", Start: f64p(10), End: f64p(13)}, 10, 20) {
		t.Fatal("duration of 3s")
	}
	if WordValid(RichWord{Text: "fuck", Start: f64p(10), End: f64p(18)}, 10, 20) {
		t.Fatal("duration over 3s")
	}
	if WordValid(RichWord{Text: "fuck", Start: f64p(math.NaN()), End: f64p(10.2)}, cueStart, cueEnd) {
		t.Fatal("nan")
	}
	if WordValid(RichWord{Text: "fuck", Start: f64p(math.Inf(1)), End: f64p(10.2)}, cueStart, cueEnd) {
		t.Fatal("inf")
	}
	if WordValid(RichWord{Text: "fuck", End: f64p(10.2)}, cueStart, cueEnd) {
		t.Fatal("nil start")
	}
	if WordValid(RichWord{Text: " ", Word: "  ", Start: f64p(10), End: f64p(10.2)}, cueStart, cueEnd) {
		t.Fatal("blank text")
	}
	if WordValid(RichWord{Text: "fuck", Start: f64p(10.2), End: f64p(10.2)}, cueStart, cueEnd) {
		t.Fatal("zero duration")
	}
}

func TestWordPlacedOnlyInCutsContainingItsTime(t *testing.T) {
	o := on()
	const pad = 0.05
	wordS, wordE := 12.2, 12.5
	hits := WordHits([]RichCue{{
		Start: 10, End: 16, Text: "say fuck now",
		Words: []RichWord{{Text: "fuck", Start: &wordS, End: &wordE}},
	}}, o)
	if len(hits) != 1 || !hits[0].Aligned || hits[0].Start != wordS || hits[0].End != wordE {
		t.Fatalf("hits %#v", hits)
	}
	cuts := []Cut{
		{SegmentID: "wide", VideoID: "v", SourceStart: 0, ExportStart: 0, Duration: 30},
		{SegmentID: "mid", VideoID: "v", SourceStart: 11, ExportStart: 100, Duration: 4},
		{SegmentID: "late", VideoID: "v", SourceStart: 13, ExportStart: 200, Duration: 10},
	}
	placed := Place(hits, cuts, pad)
	if len(placed) != 2 {
		t.Fatalf("%#v", placed)
	}
	got := map[string]Beep{}
	for _, row := range placed {
		if row.Partial || row.Word != "fuck" || row.VideoID != "v" {
			t.Fatalf("%#v", row)
		}
		got[row.SegmentID] = row
	}
	if _, ok := got["late"]; ok {
		t.Fatalf("late cut beeped %#v", placed)
	}
	wide, mid := got["wide"], got["mid"]
	if math.Abs(wide.WordStart-wordS) > 1e-6 || math.Abs(wide.WordEnd-wordE) > 1e-6 {
		t.Fatalf("wide word %#v", wide)
	}
	if math.Abs(wide.Start-(wordS-pad)) > 1e-6 || math.Abs(wide.End-(wordE+pad)) > 1e-6 {
		t.Fatalf("wide beep %#v", wide)
	}
	if math.Abs(mid.Start-(100+(wordS-11)-pad)) > 1e-6 || math.Abs(mid.End-(100+(wordE-11)+pad)) > 1e-6 {
		t.Fatalf("mid beep %#v", mid)
	}
	if math.Abs(mid.Delta-(-pad)) > 1e-6 {
		t.Fatalf("mid delta %#v", mid)
	}
}

func TestOnlyTimedFlaggedWordsGetIntervals(t *testing.T) {
	o := on()
	o.Extra = "dance"
	o.PadMS = 60
	textOnly := []RichCue{{Start: 30.57, End: 35.57, Text: "You wanna dance"}}
	untimedWords := []RichCue{{
		Start: 30.57, End: 35.57, Text: "You wanna dance",
		Words: []RichWord{{Text: "You"}, {Text: "wanna"}, {Text: "dance"}},
	}}
	for _, cues := range [][]RichCue{textOnly, untimedWords} {
		hits := WordHits(cues, o)
		if len(hits) != 1 || hits[0].Aligned || hits[0].Word != "dance" || hits[0].Start != 0 {
			t.Fatalf("%#v", hits)
		}
		placed := Place(hits, []Cut{{SourceStart: 0, ExportStart: 0, Duration: 40}}, o.PadMS/1000)
		if len(placed) != 0 {
			t.Fatalf("invented audio interval: %#v", placed)
		}
	}
	start, end := 31.0, 31.4
	timed := WordHits([]RichCue{{
		Start: 30.57, End: 35.57, Text: "You wanna dance",
		Words: []RichWord{{Text: "dance", Start: &start, End: &end}},
	}}, o)
	if len(timed) != 1 || !timed[0].Aligned {
		t.Fatalf("timed %#v", timed)
	}
	placed := Place(timed, []Cut{{SourceStart: 0, ExportStart: 0, Duration: 40}}, 0.06)
	if len(placed) != 1 || placed[0].Untimed || math.Abs(placed[0].Start-30.94) > 1e-6 || math.Abs(placed[0].End-31.46) > 1e-6 {
		t.Fatalf("timed beep used the cue %#v", placed)
	}
}

func TestUntimedWordWithoutCueSpanDoesNotBeepNeighbors(t *testing.T) {
	o := on()
	prevS, prevE := 10.0, 10.2
	nextS, nextE := 10.8, 11.0
	hits := WordHits([]RichCue{{
		Start: 0, End: 0, Text: "say shit now",
		Words: []RichWord{
			{Text: "say", Start: &prevS, End: &prevE},
			{Text: "shit"},
			{Text: "now", Start: &nextS, End: &nextE},
		},
	}}, o)
	if len(hits) != 1 || hits[0].Aligned {
		t.Fatalf("%#v", hits)
	}
	placed := Place(hits, []Cut{{SourceStart: 0, ExportStart: 0, Duration: 20}}, 0.06)
	if len(placed) != 0 {
		t.Fatalf("invented an audio interval: %#v", placed)
	}
}

func TestUntimedWordWithoutCueOrNeighborsDoesNotBeepSegment(t *testing.T) {
	placed := Place(WordHits([]RichCue{{Start: 0, End: 0, Text: "shit"}}, on()), []Cut{{
		SourceStart: 4, ExportStart: 1, Duration: 3,
	}}, 0.06)
	if len(placed) != 0 {
		t.Fatalf("invented an audio interval: %#v", placed)
	}
}

func TestDisabledCensorDoesNotBeepUntimedWord(t *testing.T) {
	o := on()
	o.Enabled = false
	o.Extra = "dance"
	if hits := WordHits([]RichCue{{Start: 30.57, End: 35.57, Text: "You wanna dance"}}, o); len(hits) != 0 {
		t.Fatalf("disabled censor matched %#v", hits)
	}
	if placed := Place(nil, []Cut{{SourceStart: 0, ExportStart: 0, Duration: 40}}, 0); len(placed) != 0 {
		t.Fatalf("%#v", placed)
	}
}

func TestSplitHyphenatedBlockedCompoundsResolveFromConsecutiveWords(t *testing.T) {
	o := on()
	for _, tc := range []struct {
		name  string
		text  string
		words []RichWord
		start float64
		end   float64
	}{
		{
			name: "bull-shit",
			text: "total bull-shit right now",
			words: []RichWord{
				{Text: "total", Start: f64p(10.0), End: f64p(10.2)},
				{Text: "bull", Start: f64p(10.3), End: f64p(10.5)},
				{Text: "shit", Start: f64p(10.5), End: f64p(10.8)},
				{Text: "right", Start: f64p(10.9), End: f64p(11.1)},
				{Text: "now", Start: f64p(11.1), End: f64p(11.3)},
			},
			start: 10.3, end: 10.8,
		},
		{
			name: "mother-fucker",
			text: "that mother-fucker ran",
			words: []RichWord{
				{Text: "that", Start: f64p(20.0), End: f64p(20.1)},
				{Text: "mother", Start: f64p(20.2), End: f64p(20.4)},
				{Text: "fucker", Start: f64p(20.4), End: f64p(20.7)},
				{Text: "ran", Start: f64p(20.8), End: f64p(21.0)},
			},
			start: 20.2, end: 20.7,
		},
		{
			name: "f-u-c-k",
			text: "spelled f-u-c-k out",
			words: []RichWord{
				{Text: "spelled", Start: f64p(30.0), End: f64p(30.2)},
				{Text: "f", Start: f64p(30.3), End: f64p(30.4)},
				{Text: "u", Start: f64p(30.4), End: f64p(30.5)},
				{Text: "c", Start: f64p(30.5), End: f64p(30.6)},
				{Text: "k", Start: f64p(30.6), End: f64p(30.7)},
				{Text: "out", Start: f64p(30.8), End: f64p(31.0)},
			},
			start: 30.3, end: 30.7,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hits := WordHits([]RichCue{{Start: tc.start - 1, End: tc.end + 1, Text: tc.text, Words: tc.words}}, o)
			if len(hits) != 1 || !hits[0].Aligned || hits[0].Start != tc.start || hits[0].End != tc.end {
				t.Fatalf("got %#v, want 1 aligned hit [%v,%v]", hits, tc.start, tc.end)
			}
		})
	}
}

func f64p(v float64) *float64 { return &v }

func TestMatchStoredTokenPunctuation(t *testing.T) {
	for _, text := range []string{"well—shit", "oh,shit", "oh shit", "shit/wow"} {
		cue := RichCue{Start: 1, End: 2, Text: text, Words: []RichWord{{Text: text, Start: f64p(1.2), End: f64p(1.7)}}}
		hits := WordHits([]RichCue{cue}, on())
		if len(hits) != 1 || !hits[0].Aligned || hits[0].Start != 1.2 || hits[0].End != 1.7 {
			t.Errorf("missed stored interval for %q: %+v", text, hits)
		}
	}
}

func TestSplitCompoundDoesNotHideMissingRepeat(t *testing.T) {
	for _, text := range []string{"bull-shit shit", "shit bull-shit"} {
		cue := RichCue{Start: 1, End: 4, Text: text, Words: []RichWord{
			{Text: "bull", Start: f64p(1.2), End: f64p(1.4)}, {Text: "shit", Start: f64p(1.4), End: f64p(1.7)},
		}}
		hits := WordHits([]RichCue{cue}, on())
		if len(hits) != 2 || hits[0].Aligned == hits[1].Aligned {
			t.Errorf("compound reused a stored token for %q: %+v", text, hits)
		}
	}
}

func TestSplitCompoundDurationAndOrdering(t *testing.T) {
	cue := RichCue{Start: 1, End: 5, Text: "f-u-c-k", Words: []RichWord{
		{Text: "fu", Start: f64p(1), End: f64p(2.5)}, {Text: "ck", Start: f64p(2.5), End: f64p(4)},
	}}
	if hits := WordHits([]RichCue{cue}, on()); len(hits) != 1 || !hits[0].Aligned {
		t.Fatalf("lost split word at max duration: %+v", hits)
	}
	cue.Words[1].Start = f64p(0.9)
	if hits := WordHits([]RichCue{cue}, on()); len(hits) != 1 || hits[0].Aligned {
		t.Fatalf("used reversed split timing: %+v", hits)
	}
}
