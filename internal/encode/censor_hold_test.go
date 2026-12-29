package encode

import (
	"encoding/json"
	"errors"
	"math"
	"testing"

	"thirdcoast.systems/rewind/pkg/censor"
)

func TestNativeWordTimingsKeepMutesAndRequireRenderedAudio(t *testing.T) {
	for _, mode := range []string{"silence", "tone"} {
		j := &censorJob{opt: censor.Options{Enabled: true, Mode: mode}, result: CensorResult{
			WordsAligned: 1, WordsFlagged: 1,
			Spans:            []CensorSpan{{Word: "word", Start: 4, End: 4.3}},
			UnconfirmedWords: []FailedWord{{VideoID: "source", SourceTime: 8, ExportTime: 4}},
		}}
		if err := j.preflight(); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			report *censor.AudioVerification
			block  bool
		}{
			{nil, true},
			{&censor.AudioVerification{Status: "failed", Required: 1, Checked: 1}, true},
			{&censor.AudioVerification{Status: "passed", Required: 1}, true},
			{&censor.AudioVerification{Status: "passed", Required: 1, Checked: 1}, false},
		} {
			j.result.AudioVerification = tc.report
			r := j.censorResult()
			raw, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			if block, reason := censor.NeedsReexport(raw); block != tc.block || len(r.UnconfirmedWords) != 1 || r.Spans[0].SourceMeasured {
				t.Fatalf("mode=%s report=%+v block=%t reason=%s", mode, tc.report, block, reason)
			}
		}
	}
}

func TestPreflightPassageRepairOnlyForUnresolvedSourceTiming(t *testing.T) {
	words := []FailedWord{{VideoID: "source", SourceTime: 1800.3, ExportTime: 4}}
	for _, tc := range []struct {
		result CensorResult
		repair bool
	}{
		{CensorResult{UnalignedWords: words}, true},
		{CensorResult{UnconfirmedWords: words, WordsFlagged: 1, WordsAligned: 1}, false},
		{CensorResult{FailedWords: words, UnconfirmedWords: words}, false},
		{CensorResult{WordsFlagged: 2, WordsAligned: 1}, false},
	} {
		j := &censorJob{opt: censor.Options{Enabled: true, Mode: "tone"}, result: tc.result}
		var timing *exportTimingError
		if err := j.preflight(); err == nil || !j.failed || errors.As(err, &timing) != tc.repair {
			t.Fatalf("preflight %v, repair=%v, failed=%v", err, tc.repair, j.failed)
		}
		if tc.repair && (len(timing.words) != 1 || timing.words[0] != words[0]) {
			t.Fatalf("lost source occurrence: %v", timing.words)
		}
	}
}

func TestExportPassageBounds(t *testing.T) {
	words := []FailedWord{
		{VideoID: "a", SourceTime: 1000.81, ExportTime: 3},
		{VideoID: "a", SourceTime: 1031.23, ExportTime: 22},
		{VideoID: "b", SourceTime: 1048.01},
		{VideoID: "a", SourceTime: 1101.1},
	}
	r, ok := exportPassage(words, 1800)
	if !ok || r.Start != 980 || r.End != 1052 {
		t.Fatalf("wrong passage: %+v", r)
	}
	r, ok = exportPassage([]FailedWord{{SourceTime: 1}}, 11)
	if !ok || r.Start != 0 || r.End != 11 {
		t.Fatalf("short file: %+v", r)
	}
	for _, at := range []float64{-1, 100, math.Inf(1), math.NaN()} {
		if _, ok := exportPassage([]FailedWord{{SourceTime: at}}, 100); ok {
			t.Fatalf("accepted %v", at)
		}
	}
}

func TestSingleDisputeIncludesFollowingSpeech(t *testing.T) {
	cue := func(a, b float64) storedCue { return storedCue{RichCue: censor.RichCue{Start: a, End: b}} }
	cues := []storedCue{cue(7.88, 11.64), cue(11.64, 14), cue(14, 17.8)}
	r := focusedExportPassage(cues, 12.49)
	if r.Start != 11.64 || r.End != 17.8 {
		t.Fatalf("lost neighboring speech: %+v", r)
	}
	for _, bad := range [][]storedCue{{cue(11, 13)}, {cue(11, 13), cue(12, 19)}, {cue(11, 13), cue(16, 20)}, {cue(0, 40)}} {
		if r := focusedExportPassage(bad, 12.49); r.End != 0 {
			t.Fatalf("unsafe partial cue: %+v", r)
		}
	}
}
