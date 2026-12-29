package wordalign

import (
	"context"
	"errors"
	"strings"
	"testing"
	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/censor"
)

type windowMeasurements map[int64][]alignment.Word

type wordCheckFixture struct {
	windowMeasurements
	scriptedAligner
}

type measureFunc func(alignment.Request, int64) []alignment.Word

func TestCompoundNeedsMatchingASRAndBothSourceMeasurements(t *testing.T) {
	start, end, score := 4.5, 6.0, .8
	cue := censor.RichCue{Start: 4, End: 6, Text: "a sandbag.", Words: []censor.RichWord{{Text: "a"}, {Text: "sandbag.", Start: &start, End: &end}}}
	fresh := []captions.Cue{{Words: []captions.Word{{Text: "sand", Start: 4.8, End: 5.25}, {Text: "bag.", Start: 5.2, End: 5.6}}}}
	disagree := false
	client := measureFunc(func(req alignment.Request, pad int64) []alignment.Word {
		if req.Text != "a sand bag" || req.AudioPath != "source" {
			t.Fatalf("unexpected measurement %+v", req)
		}
		endUS := int64(5_500_000)
		if disagree && pad == longWordPads[1] {
			endUS += 200_000
		}
		return []alignment.Word{{Text: "a", StartUS: 4_300_000, EndUS: 4_400_000, Score: &score},
			{Text: "sand", StartUS: 4_900_000, EndUS: 5_100_000, Score: &score}, {Text: "bag", StartUS: 5_180_000, EndUS: endUS, Score: &score}}
	})
	got, ok, err := MeasureRecognizedCompound(context.Background(), client, "source", "en", cue, 1, fresh)
	if err != nil || !ok || !got.SourceMeasured || got.Text != "sandbag." || got.StartUS != 4_900_000 || got.EndUS != 5_500_000 {
		t.Fatalf("compound: %+v, %v, %v", got, ok, err)
	}
	disagree = true
	if _, ok, err := MeasureRecognizedCompound(context.Background(), client, "source", "en", cue, 1, fresh); ok || err != nil {
		t.Fatalf("disagreeing measurements: %v, %v", ok, err)
	}
}

func (f measureFunc) Measure(_ context.Context, req alignment.Request, pad int64) ([]alignment.Word, error) {
	return f(req, pad), nil
}

func TestRepeatedSwearNeedsTheSameOccurrenceInBothWindows(t *testing.T) {
	start, end, score := 5.1, 6.4, .8
	cue := censor.RichCue{Start: 5, End: 7, Text: "fuck yes", Words: []censor.RichWord{{Text: "fuck", Start: &start, End: &end}, {Text: "yes"}}}
	neighbors := cueNeighbors{Before: &censor.RichCue{Start: 2, End: 5, Text: "fuck yes"}, After: &censor.RichCue{Start: 7, End: 8, Text: "done"}}
	word := func(t string, a int64) alignment.Word {
		return alignment.Word{Text: t, StartUS: a, EndUS: a + 200_000, Score: &score}
	}
	calls := 0
	reader := measureFunc(func(req alignment.Request, pad int64) []alignment.Word {
		calls++
		if req.Text == cue.Text {
			a := int64(5_200_000)
			if pad == longWordPads[1] {
				a = 6_000_000
			}
			return []alignment.Word{word("fuck", a), word("yes", 6_500_000)}
		}
		if req.Text != "fuck yes fuck yes done" || req.StartUS != 2_000_000 || req.EndUS != 8_000_000 {
			t.Fatalf("unexpected context %+v", req)
		}
		return []alignment.Word{word("fuck", 2_400_000), word("yes", 3_000_000), word("fuck", 6_100_000), word("yes", 6_500_000), word("done", 7_500_000)}
	})
	patches, err := measureLongWords(context.Background(), reader, "sample", "en", cue, []int{0}, neighbors)
	if err != nil || calls != 4 || patches[0].StartUS != 6_100_000 {
		t.Fatalf("calls=%d patches=%+v err=%v", calls, patches, err)
	}
}

func TestTimedPlaybackRetriesDisagreementWithNeighbor(t *testing.T) {
	start, end, score := 1.2, 1.4, .9
	cue := censor.RichCue{Start: 1, End: 3, Text: "fuck", Words: []censor.RichWord{{Text: "fuck", Start: &start, End: &end}}}
	n := cueNeighbors{Before: &censor.RichCue{Start: 0, End: 1, Text: "fuck"}}
	for _, confident := range []bool{true, false} {
		calls := 0
		reader := measureFunc(func(req alignment.Request, pad int64) []alignment.Word {
			calls++
			w := alignment.Word{Text: "fuck", StartUS: 2100000, EndUS: 2300000, Score: &score}
			if req.Text == cue.Text {
				if pad == 500000 {
					w.StartUS, w.EndUS = 1200000, 1400000
				}
				return []alignment.Word{w}
			}
			low := .12
			if !confident {
				w.Score = &low
			}
			if pad == 500000 {
				w.EndUS += 30000
			}
			return []alignment.Word{{Text: "fuck", StartUS: 300000, EndUS: 550000, Score: &score}, w}
		})
		targets := []int{0}
		patches, err := measureTargets(context.Background(), reader, "path", "en", cue, nil, targets, n)
		got := applyPlaybackMeasurements(cue, patches, nil, targets).Words[0]
		if err != nil || calls != 4 || got.SourceMeasured != confident {
			t.Fatalf("result %+v calls %d err %v", got, calls, err)
		}
		if confident && (*got.Start != 2.1 || *got.End != 2.33) {
			t.Fatal("lost the second occurrence or the later edge")
		}
		if !confident && (*got.Start != start || *got.End != end) {
			t.Fatal("untrusted source replaced native coordinates")
		}
	}
}

func TestPausedCensorWordUsesSourceAudioAndKeepsOrdinaryWhisperTimes(t *testing.T) {
	raw := []byte(`[{"start":7850.91,"end":7855.41,"text":"Oh fuck","words":[{"text":"Oh","start":7851.81,"end":7851.91},{"text":"fuck","start":7851.91,"end":7855.41}]}]`)
	score := .8
	heard := []alignment.Word{
		{Text: "Oh", StartUS: 7853205000, EndUS: 7853326000, Score: &score},
		{Text: "fuck", StartUS: 7853426000, EndUS: 7853647000, Score: &score},
	}
	for _, tc := range []struct {
		name       string
		start, end int64
		disagree   bool
	}{
		{"pause before swear", 7853426000, 7853647000, false},
		{"drawn-out swear", 7851940000, 7853647000, false},
		{"inconsistent recordings", 7853426000, 7853647000, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cues, err := censor.LoadRich(raw)
			if err != nil {
				t.Fatal(err)
			}
			if !censor.CueNeedsAlignment(cues[0], censorOn()) {
				t.Fatal("accepted an interval beyond WordMaxDur")
			}
			a := append([]alignment.Word(nil), heard...)
			a[1].StartUS, a[1].EndUS = tc.start, tc.end
			b := append([]alignment.Word(nil), a...)
			b[1].StartUS += 1_000
			if tc.disagree {
				b[1].StartUS -= 500_000
			}
			client := wordCheckFixture{windowMeasurements: windowMeasurements{200_000: a, 500_000: b}}
			tr := &Transcript{Path: "/downloads/test", Lang: "en", BaseRaw: raw, Cues: cues, Align: map[int]struct{}{0: {}}}
			err = AlignCues(context.Background(), client, tr, censorOn())
			if tc.disagree {
				if err == nil || tr.Aligned != nil {
					t.Fatalf("disputed interval accepted: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := censor.LoadRich(tr.Aligned)
			if err != nil {
				t.Fatal(err)
			}
			hits := censor.WordHits(got, censorOn())
			if len(hits) != 1 || !hits[0].Aligned || hits[0].Start != float64(tc.start)/1e6 || hits[0].End != float64(tc.end)/1e6 ||
				!got[0].Words[1].SourceMeasured || *got[0].Words[0].Start != 7851.81 || censor.CueNeedsAlignment(got[0], censorOn()) {
				t.Fatalf("repaired source: %s", tr.Aligned)
			}
		})
	}
}

func (m windowMeasurements) Measure(_ context.Context, _ alignment.Request, pad int64) ([]alignment.Word, error) {
	return m[pad], nil
}

func TestMeasureWordsUsesBothEdgesAndTokenOccurrence(t *testing.T) {
	at := func(v float64) *float64 { return &v }
	cue := censor.RichCue{Start: 9, End: 15, Text: "yes yes yes yes", Words: []censor.RichWord{
		{Text: "yes", Start: at(10.5), End: at(11.3)},
		{Text: "yes", Start: at(11.1), End: at(11.2)},
		{Text: "yes", Start: at(13), End: at(13.4)},
		{Text: "yes", Start: at(14.1), End: at(14.3)},
	}}
	first := []alignment.Word{
		{Text: "yes", StartUS: 10000000, EndUS: 10400000, Score: at(.8)},
		{Text: "yes", StartUS: 11700000, EndUS: 12300000, Score: at(.8)},
		{Text: "yes", StartUS: 13500000, EndUS: 13600000, Score: at(0)},
		{Text: "yes", StartUS: 14100000, EndUS: 14300000, Score: at(.8)},
	}
	second := append([]alignment.Word(nil), first...)
	for i := range second {
		second[i].StartUS += 11000
		second[i].EndUS += 9000
	}
	got, err := MeasureWords(context.Background(), windowMeasurements{0: first, 450000: second}, "sample", "en", cue)
	if err != nil || len(got) != 3 || got[0].StartUS != 10000000 || got[0].EndUS != 10400000 || got[1].StartUS != 11700000 || got[1].EndUS != 12300000 || !got[2].Untimed {
		t.Fatalf("measured corrections = %+v, %v", got, err)
	}
}

func TestNativeWordTimesSurviveColdPreviewAndExport(t *testing.T) {
	a, b := 1.1, 1.32
	cue := censor.RichCue{Start: 1, End: 2, Text: "fuck", Words: []censor.RichWord{{Text: "fuck", Start: &a, End: &b}}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	source := &SourceMeasurements{directory: t.TempDir()}
	for _, wait := range []bool{false, true} {
		got, pending, err := source.Apply(ctx, []censor.RichCue{cue}, 0, censorOn(), wait)
		if err != nil || pending || got.Words[0].Start != &a || got.Words[0].End != &b {
			t.Fatalf("wait=%v pending=%v cue=%+v err=%v", wait, pending, got, err)
		}
	}
}

func TestMeasurementMapsSpokenWordsPastPunctuationAndMissingRepeats(t *testing.T) {
	score := .9
	cue := censor.RichCue{Start: 0, End: 4, Text: ". fuck fuck now", Words: []censor.RichWord{
		{Text: "."}, {Text: "fuck"}, {Text: "now"},
	}}
	words := []alignment.Word{
		{Text: "fuck", StartUS: 400_000, EndUS: 600_000, Score: &score},
		{Text: "fuck", StartUS: 800_000, EndUS: 900_000, Score: &score},
		{Text: "now", StartUS: 1_000_000, EndUS: 1_100_000, Score: &score},
	}
	got, err := MeasureWords(context.Background(), windowMeasurements{0: words, 450_000: words}, "test", "en", cue)
	if err != nil || !got[0].Untimed || !got[1].Untimed || got[2].StartUS != 1_000_000 {
		t.Fatalf("token mapping: %+v, %v", got, err)
	}
}

func TestOmittedRepeatedCensorWordRequiresItsOwnTime(t *testing.T) {
	a, b := 1.1, 1.32
	in := censor.RichCue{Start: 1, End: 2, Text: "oh fuck fuck.", Words: []censor.RichWord{{Text: "oh", Start: &a, End: &b}, {Text: "fuck", Start: &a, End: &b}}}
	got := IncludeOmittedWords(in)
	if len(got.Words) != 3 || got.Words[0].Start != &a || got.Words[1].Start != nil || got.Words[2].Start != nil || in.Words[1].Start == nil {
		t.Fatalf("rewritten words: %+v", got.Words)
	}
}

func TestRepairInsertsOmittedWordAndKeepsNativeTiming(t *testing.T) {
	raw := []byte(`[{"start":1,"end":2,"text":"oh fuck","words":[{"w":"oh","start":1.1,"end":1.32,"p":0.8}]}]`)
	got, err := ReplaceCueWords(raw, 0, []alignment.Word{{Text: "oh", StartUS: 1000000, EndUS: 1150000}, {Text: "fuck", StartUS: 1400000, EndUS: 1720000}})
	if err != nil {
		t.Fatal(err)
	}
	cues, err := censor.LoadRich(got)
	if err != nil || len(cues) != 1 || len(cues[0].Words) != 2 {
		t.Fatalf("repaired cues %s: %v", got, err)
	}
	if *cues[0].Words[0].Start != 1.1 || *cues[0].Words[0].End != 1.32 || *cues[0].Words[1].Start != 1.4 || !strings.Contains(string(got), `"p":0.8`) {
		t.Fatalf("repair changed native evidence: %s", got)
	}
}

func TestRepairRejectsWordPlacedBeforeStoredPredecessor(t *testing.T) {
	raw := []byte(`[{"start":10,"end":16,"text":"you pissed","words":[{"w":"you","start":10.2,"end":12},{"w":"pissed","start":12,"end":16}]}]`)
	_, err := ReplaceCueWords(raw, 0, []alignment.Word{
		{Text: "you", StartUS: 9500000, EndUS: 9750000},
		{Text: "pissed", StartUS: 9780000, EndUS: 9980000},
	})
	if err == nil || !strings.Contains(err.Error(), "word order") {
		t.Fatalf("reversed repair: %v", err)
	}
}

func TestRepairKeepsStoredCueBoundsWhenUsingNeighborAudio(t *testing.T) {
	raw := []byte(`[{"start":10,"end":11,"text":"hello","speaker":"manual","words":[]}]`)
	got, err := ReplaceCueWords(raw, 0, []alignment.Word{{Text: "hello", StartUS: 9_980_000, EndUS: 10_220_000}})
	if err != nil {
		t.Fatal(err)
	}
	cues, err := censor.LoadRich(got)
	if err != nil || len(cues) != 1 || cues[0].Start != 10 || cues[0].End != 11 || !strings.Contains(string(got), `"speaker":"manual"`) {
		t.Fatalf("changed saved caption: %s (%v)", got, err)
	}
	for _, word := range []alignment.Word{
		{Text: "hello", StartUS: 1_000_000, EndUS: 1_300_000},
		{Text: "hello", StartUS: 15_000_000, EndUS: 15_500_000},
		{Text: "hello", StartUS: 9_000_000, EndUS: 13_000_000},
	} {
		if _, err := ReplaceCueWords(raw, 0, []alignment.Word{word}); !errors.Is(err, ErrUnconfirmedWord) {
			t.Fatalf("accepted invalid context timing %+v: %v", word, err)
		}
	}
}
