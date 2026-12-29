package wordalign

import (
	"context"
	"math"
	"testing"

	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/pkg/censor"
)

type scriptedAligner struct {
	result alignment.Result
	err    error
}

func (s scriptedAligner) Align(context.Context, alignment.Request) (alignment.Result, error) {
	return s.result, s.err
}

func censorOn() censor.Options {
	options := censor.Options{Enabled: true, Moderate: true, Mode: "silence", Mask: "asterisks"}
	options.Normalize()
	return options
}

func TestAlignCuesKeepsInWindowSwearWhenFirstTokenIsOutside(t *testing.T) {
	raw := []byte(`[{"start":5501.8,"end":5511.46,"text":"Throwing goddamn fucking chicken","words":[
		{"text":"Throwing","start":5501.8,"end":5505.76},
		{"text":"goddamn","start":5505.76,"end":5509.17},
		{"text":"fucking","start":5509.44,"end":5509.7},
		{"text":"chicken","start":5509.7,"end":5510.06}
	]}]`)
	cues, err := censor.LoadRich(raw)
	if err != nil {
		t.Fatal(err)
	}
	transcript := &Transcript{
		VideoID: "v", Path: "/downloads/video/source.mp4", Lang: "en",
		BaseRaw: append([]byte(nil), raw...), Cues: cues, Align: map[int]struct{}{0: {}},
	}
	window := &alignment.CueWindowError{
		Index: 0,
		Words: []alignment.Word{
			{Text: "Throwing", StartUS: 5_500_900_000, EndUS: 5_501_200_000},
			{Text: "goddamn", StartUS: 5_508_800_000, EndUS: 5_509_200_000},
			{Text: "fucking", StartUS: 5_509_500_000, EndUS: 5_509_800_000},
			{Text: "chicken", StartUS: 5_509_800_000, EndUS: 5_510_100_000},
		},
		Outside: []bool{true, false, false, false},
	}
	if err := AlignCues(context.Background(), scriptedAligner{err: window}, transcript, censorOn()); err != nil {
		t.Fatal(err)
	}
	got, err := censor.LoadRich(transcript.Aligned)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Text != cues[0].Text || got[0].Start != 5501.8 || got[0].End != 5511.46 {
		t.Fatalf("cue bounds or text changed: %#v", got)
	}
	word := got[0].Words[1]
	if word.Text != "goddamn" || word.Start == nil || word.End == nil || math.Abs(*word.Start-5508.8) > 1e-3 || math.Abs(*word.End-5509.2) > 1e-3 {
		t.Fatalf("overlong word was not repaired: %#v", word)
	}
	fucking := got[0].Words[2]
	if fucking.Start == nil || fucking.End == nil || math.Abs(*fucking.Start-5509.44) > 1e-6 || math.Abs(*fucking.End-5509.7) > 1e-6 {
		t.Fatalf("stored fucking time moved: %#v", fucking)
	}
	throwing := got[0].Words[0]
	if throwing.Start == nil || math.Abs(*throwing.Start-5501.8) > 1e-6 {
		t.Fatalf("outside token was written: %#v", throwing)
	}
	for _, hit := range censor.WordHits(got, censorOn()) {
		if !hit.Aligned {
			t.Fatalf("flagged word still untimed: %#v", hit)
		}
	}
}

func TestAlignCuesRejectsSwearPlacedOutsideTheCue(t *testing.T) {
	raw := []byte(`[{"start":5501.8,"end":5511.46,"text":"Throwing goddamn fucking chicken","words":[
		{"text":"Throwing","start":5501.8,"end":5505.76},
		{"text":"goddamn","start":5505.76,"end":5509.17},
		{"text":"fucking","start":5509.44,"end":5509.7},
		{"text":"chicken","start":5509.7,"end":5510.06}
	]}]`)
	cues, err := censor.LoadRich(raw)
	if err != nil {
		t.Fatal(err)
	}
	transcript := &Transcript{
		VideoID: "v", Path: "/downloads/video/source.mp4", Lang: "en",
		BaseRaw: append([]byte(nil), raw...), Cues: cues, Align: map[int]struct{}{0: {}},
	}
	window := &alignment.CueWindowError{
		Index: 1,
		Words: []alignment.Word{
			{Text: "Throwing", StartUS: 5_502_000_000, EndUS: 5_502_300_000},
			{Text: "goddamn", StartUS: 5_500_900_000, EndUS: 5_501_200_000},
			{Text: "fucking", StartUS: 5_509_440_000, EndUS: 5_509_700_000},
			{Text: "chicken", StartUS: 5_509_700_000, EndUS: 5_510_060_000},
		},
		Outside: []bool{false, true, false, false},
	}
	err = AlignCues(context.Background(), scriptedAligner{err: window}, transcript, censorOn())
	if err == nil || transcript.Aligned != nil {
		t.Fatalf("accepted unreliable alignment: %v", err)
	}
}

func TestAlignCuesRejectsInCuePlacementOnThePreviousSentence(t *testing.T) {
	raw := []byte(`[{"start":5501.8,"end":5511.46,"text":"Throwing goddamn fucking chicken","words":[
		{"text":"Throwing","start":5501.8,"end":5505.76},
		{"text":"goddamn","start":5505.76,"end":5509.17},
		{"text":"fucking","start":5509.44,"end":5509.7},
		{"text":"chicken","start":5509.7,"end":5510.06}
	]}]`)
	cues, err := censor.LoadRich(raw)
	if err != nil {
		t.Fatal(err)
	}
	transcript := &Transcript{
		VideoID: "v", Path: "/downloads/video/source.mp4", Lang: "en",
		BaseRaw: append([]byte(nil), raw...), Cues: cues, Align: map[int]struct{}{0: {}},
	}
	// Inside a long cue, but on the previous sentence: it does not overlap
	// the stored smear, so it must not become the bleep.
	window := &alignment.CueWindowError{
		Index: 0,
		Words: []alignment.Word{
			{Text: "Throwing", StartUS: 5_500_650_000, EndUS: 5_501_291_000},
			{Text: "goddamn", StartUS: 5_501_331_000, EndUS: 5_501_952_000},
			{Text: "fucking", StartUS: 5_501_992_000, EndUS: 5_502_273_000},
			{Text: "chicken", StartUS: 5_502_293_000, EndUS: 5_502_533_000},
		},
		Outside: []bool{true, false, false, false},
	}
	err = AlignCues(context.Background(), scriptedAligner{err: window}, transcript, censorOn())
	if err == nil || transcript.Aligned != nil {
		t.Fatalf("accepted unreliable alignment: %v", err)
	}
}

type recordingAligner struct {
	startUS int64
	result  alignment.Result
}

func (s *recordingAligner) Align(_ context.Context, req alignment.Request) (alignment.Result, error) {
	s.startUS = req.StartUS
	return s.result, nil
}

func TestAlignCuesTightensLongCueAndKeepsStoredWordTimes(t *testing.T) {
	raw := []byte(`[{"start":5501.8,"end":5511.46,"text":"Throwing goddamn fucking chicken","words":[
		{"text":"Throwing","start":5501.8,"end":5505.76},
		{"text":"goddamn","start":5505.76,"end":5509.17},
		{"text":"fucking","start":5509.44,"end":5509.7},
		{"text":"chicken","start":5509.7,"end":5510.06}
	]}]`)
	cues, err := censor.LoadRich(raw)
	if err != nil {
		t.Fatal(err)
	}
	transcript := &Transcript{
		VideoID: "v", Path: "/downloads/video/source.mp4", Lang: "en",
		BaseRaw: append([]byte(nil), raw...), Cues: cues, Align: map[int]struct{}{0: {}},
	}
	aligner := &recordingAligner{result: alignment.Result{Words: []alignment.Word{
		{Text: "Throwing", StartUS: 5_506_253_000, EndUS: 5_508_459_000},
		{Text: "goddamn", StartUS: 5_508_499_000, EndUS: 5_509_241_000},
		{Text: "fucking", StartUS: 5_509_341_000, EndUS: 5_509_802_000},
		{Text: "chicken", StartUS: 5_509_903_000, EndUS: 5_510_384_000},
	}}}
	if err := AlignCues(context.Background(), aligner, transcript, censorOn()); err != nil {
		t.Fatal(err)
	}
	if aligner.startUS <= 5_501_800_000 {
		t.Fatalf("alignment window was not narrowed: %d", aligner.startUS)
	}
	got, err := censor.LoadRich(transcript.Aligned)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Start != 5501.8 || got[0].End != 5511.46 {
		t.Fatalf("cue bounds changed: %v-%v", got[0].Start, got[0].End)
	}
	goddamn := got[0].Words[1]
	if goddamn.Start == nil || math.Abs(*goddamn.Start-5508.499) > 1e-3 || goddamn.End == nil || math.Abs(*goddamn.End-5509.241) > 1e-3 {
		t.Fatalf("overlong goddamn was not repaired: %#v", goddamn)
	}
	fucking := got[0].Words[2]
	if fucking.Start == nil || math.Abs(*fucking.Start-5509.44) > 1e-6 {
		t.Fatalf("stored fucking moved: %#v", fucking)
	}
}

func TestAlignCuesRejectsSwearSpanAtLeastThreeSeconds(t *testing.T) {
	raw := []byte(`[{"start":5501.8,"end":5511.46,"text":"Throwing goddamn","words":[
		{"text":"Throwing","start":5501.8,"end":5505.76},
		{"text":"goddamn","start":5505.76,"end":5509.17}
	]}]`)
	cues, err := censor.LoadRich(raw)
	if err != nil {
		t.Fatal(err)
	}
	transcript := &Transcript{
		VideoID: "v", Path: "/downloads/video/source.mp4", Lang: "en",
		BaseRaw: append([]byte(nil), raw...), Cues: cues, Align: map[int]struct{}{0: {}},
	}
	window := &alignment.CueWindowError{
		Index: 0,
		Words: []alignment.Word{
			{Text: "Throwing", StartUS: 5_500_900_000, EndUS: 5_501_200_000},
			{Text: "goddamn", StartUS: 5_506_000_000, EndUS: 5_509_000_000},
		},
		Outside: []bool{true, false},
	}
	err = AlignCues(context.Background(), scriptedAligner{err: window}, transcript, censorOn())
	if err == nil || transcript.Aligned != nil {
		t.Fatalf("accepted unreliable alignment: %v", err)
	}
}

type recoveryAligner struct {
	alignFn        func(alignment.Request) (alignment.Result, error)
	alignPartialFn func(alignment.Request) (alignment.Result, error)
	calls          []string
}

func (r *recoveryAligner) Align(_ context.Context, req alignment.Request) (alignment.Result, error) {
	r.calls = append(r.calls, "align:"+req.Text)
	return r.alignFn(req)
}

func (r *recoveryAligner) AlignPartial(_ context.Context, req alignment.Request) (alignment.Result, error) {
	r.calls = append(r.calls, "partial:"+req.Text)
	return r.alignPartialFn(req)
}

func TestAlignCuesHandlesMultiAsteriskMasksAndRestoresSurface(t *testing.T) {
	raw := []byte(`[{"start":10,"end":12,"text":"we said f**k and sh!t today"}]`)
	cues, err := censor.LoadRich(raw)
	if err != nil {
		t.Fatal(err)
	}
	tr := &Transcript{
		VideoID: "v", Path: "/downloads/v/source.mp4", Lang: "en",
		BaseRaw: append([]byte(nil), raw...), Cues: cues, Align: map[int]struct{}{0: {}},
	}
	aligner := &recoveryAligner{
		alignFn: func(req alignment.Request) (alignment.Result, error) {
			if req.Text != "we said fuck and shit today" {
				t.Fatalf("aligner received %q, want unmasked text", req.Text)
			}
			return alignment.Result{Words: []alignment.Word{
				{Text: "we", StartUS: 10_000_000, EndUS: 10_200_000},
				{Text: "said", StartUS: 10_200_000, EndUS: 10_400_000},
				{Text: "fuck", StartUS: 10_450_000, EndUS: 10_700_000},
				{Text: "and", StartUS: 10_750_000, EndUS: 10_900_000},
				{Text: "shit", StartUS: 10_950_000, EndUS: 11_200_000},
				{Text: "today", StartUS: 11_250_000, EndUS: 11_600_000},
			}}, nil
		},
	}
	if err := AlignCues(context.Background(), aligner, tr, censorOn()); err != nil {
		t.Fatal(err)
	}
	got, err := censor.LoadRich(tr.Aligned)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Words[2].Text != "f**k" || got[0].Words[4].Text != "sh!t" {
		t.Fatalf("masked surfaces not restored: %#v", got[0].Words)
	}
}

func TestAlignCuesRetriesWithNeighborContextOnOutsideCue(t *testing.T) {
	raw := []byte(`[
		{"start":8,"end":10,"text":"previous sentence here"},
		{"start":10,"end":12,"text":"fuckin is loosey goosey now"},
		{"start":12,"end":14,"text":"next phrase here"}
	]`)
	cues, err := censor.LoadRich(raw)
	if err != nil {
		t.Fatal(err)
	}
	tr := &Transcript{
		VideoID: "v", Path: "/downloads/v/source.mp4", Lang: "en",
		BaseRaw: append([]byte(nil), raw...), Cues: cues, Align: map[int]struct{}{1: {}},
	}
	aligner := &recoveryAligner{
		alignFn: func(req alignment.Request) (alignment.Result, error) {
			if req.Text == "fuckin is loosey goosey now" {
				return alignment.Result{}, &alignment.CueWindowError{
					Index:   0,
					Words:   []alignment.Word{{Text: "fuckin"}, {Text: "is"}, {Text: "loosey"}, {Text: "goosey"}, {Text: "now"}},
					Outside: []bool{true, false, false, false, false},
				}
			}
			return alignment.Result{Words: []alignment.Word{
				{Text: "previous", StartUS: 8_100_000, EndUS: 8_600_000},
				{Text: "sentence", StartUS: 8_700_000, EndUS: 9_200_000},
				{Text: "here", StartUS: 9_300_000, EndUS: 9_800_000},
				{Text: "fuckin", StartUS: 10_100_000, EndUS: 10_400_000},
				{Text: "is", StartUS: 10_450_000, EndUS: 10_600_000},
				{Text: "loosey", StartUS: 10_650_000, EndUS: 11_000_000},
				{Text: "goosey", StartUS: 11_050_000, EndUS: 11_400_000},
				{Text: "now", StartUS: 11_450_000, EndUS: 11_800_000},
				{Text: "next", StartUS: 12_100_000, EndUS: 12_400_000},
				{Text: "phrase", StartUS: 12_500_000, EndUS: 12_900_000},
				{Text: "here", StartUS: 13_000_000, EndUS: 13_400_000},
			}}, nil
		},
	}
	if err := AlignCues(context.Background(), aligner, tr, censorOn()); err != nil {
		t.Fatal(err)
	}
	if len(aligner.calls) != 2 {
		t.Fatalf("expected 2 align calls (isolated + expanded), got %v", aligner.calls)
	}
	got, err := censor.LoadRich(tr.Aligned)
	if err != nil {
		t.Fatal(err)
	}
	if len(got[1].Words) != 5 || got[1].Words[0].Start == nil || math.Abs(*got[1].Words[0].Start-10.1) > 1e-6 {
		t.Fatalf("target cue words = %#v", got[1].Words)
	}
}

func TestAlignCuesUsesPartialWhenOnlyNonFlaggedWordIsUntimedAndFailsClosedWhenSwearIsUntimed(t *testing.T) {
	raw := []byte(`[{"start":10,"end":12,"text":"xqc said fuck today"}]`)
	cues, err := censor.LoadRich(raw)
	if err != nil {
		t.Fatal(err)
	}
	tr := &Transcript{
		VideoID: "v", Path: "/downloads/v/source.mp4", Lang: "en",
		BaseRaw: append([]byte(nil), raw...), Cues: cues, Align: map[int]struct{}{0: {}},
	}
	partialOK := &recoveryAligner{
		alignFn: func(alignment.Request) (alignment.Result, error) {
			return alignment.Result{}, &alignment.CueWindowError{Index: 0}
		},
		alignPartialFn: func(alignment.Request) (alignment.Result, error) {
			return alignment.Result{Words: []alignment.Word{
				{Text: "xqc", Untimed: true},
				{Text: "said", StartUS: 10_300_000, EndUS: 10_500_000},
				{Text: "fuck", StartUS: 10_600_000, EndUS: 10_900_000},
				{Text: "today", StartUS: 11_000_000, EndUS: 11_400_000},
			}}, nil
		},
	}
	if err := AlignCues(context.Background(), partialOK, tr, censorOn()); err != nil {
		t.Fatal(err)
	}
	got, err := censor.LoadRich(tr.Aligned)
	if err != nil {
		t.Fatal(err)
	}
	hits := censor.WordHits(got, censorOn())
	if len(hits) != 1 || !hits[0].Aligned || math.Abs(hits[0].Start-10.6) > 1e-6 {
		t.Fatalf("hits = %#v", hits)
	}

	trFail := &Transcript{
		VideoID: "v", Path: "/downloads/v/source.mp4", Lang: "en",
		BaseRaw: append([]byte(nil), raw...), Cues: cues, Align: map[int]struct{}{0: {}},
	}
	partialBad := &recoveryAligner{
		alignFn: func(alignment.Request) (alignment.Result, error) {
			return alignment.Result{}, &alignment.CueWindowError{Index: 2}
		},
		alignPartialFn: func(alignment.Request) (alignment.Result, error) {
			return alignment.Result{Words: []alignment.Word{
				{Text: "xqc", StartUS: 10_100_000, EndUS: 10_250_000},
				{Text: "said", StartUS: 10_300_000, EndUS: 10_500_000},
				{Text: "fuck", Untimed: true},
				{Text: "today", StartUS: 11_000_000, EndUS: 11_400_000},
			}}, nil
		},
	}
	if err := AlignCues(context.Background(), partialBad, trFail, censorOn()); err == nil {
		t.Fatal("expected fail-closed error when flagged word is untimed")
	}
}
