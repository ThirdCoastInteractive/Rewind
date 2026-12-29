package encode

import (
	"testing"

	"thirdcoast.systems/rewind/pkg/censor"
)

func TestCatchupLongEpisodeNeedsLastWord(t *testing.T) {
	r := CensorResult{Enabled: true, Status: "failed"}
	var hits []censor.Hit
	for i := 0; i < 75; i++ {
		s := 10 + float64(i)*3
		r.UnconfirmedWords = append(r.UnconfirmedWords, FailedWord{VideoID: "v", Word: "test", SourceTime: s})
		hits = append(hits, censor.Hit{Word: "test", Start: s, End: s + .21, Aligned: true, SourceMeasured: true})
	}
	words := disputedTimings(r, "v")
	if len(words) != 75 || !confirmedTimings(words, hits) {
		t.Fatal("dropped long episode")
	}
	hits[74].SourceMeasured = false
	if confirmedTimings(words, hits) {
		t.Fatal("partial confirmation")
	}
	r.UnconfirmedWords[74].VideoID = "other"
	if disputedTimings(r, "v") != nil {
		t.Fatal("accepted mixed source")
	}
}

func TestCatchupRequiresEveryOriginalOccurrence(t *testing.T) {
	w := FailedWord{VideoID: "v", Word: "test", SourceTime: 10}
	h := censor.Hit{Word: "test", Start: 10.1, End: 10.4, Aligned: true, SourceMeasured: true}
	repeat := h
	repeat.Start, repeat.End = 10.44, 10.75
	unconfirmed := h
	unconfirmed.SourceMeasured = false
	second := w
	second.SourceTime = 10.32
	outside := h
	outside.Start, outside.End = 11, 11.3
	for _, tc := range []struct {
		name  string
		words []FailedWord
		hits  []censor.Hit
		want  bool
	}{
		{"empty", nil, []censor.Hit{h}, false},
		{"confirmed", []FailedWord{w}, []censor.Hit{h}, true},
		{"same audio used twice", []FailedWord{w, w}, []censor.Hit{h}, true},
		{"changed text", []FailedWord{w}, nil, false},
		{"timed but not measured", []FailedWord{w}, []censor.Hit{unconfirmed}, false},
		{"different occurrence", []FailedWord{w}, []censor.Hit{outside}, false},
		{"repeated token", []FailedWord{w}, []censor.Hit{h, repeat}, false},
		{"one measurement for two words", []FailedWord{w, second}, []censor.Hit{h}, false},
		{"missing nearby time", []FailedWord{w}, []censor.Hit{h, {Word: "test", CueStart: 9, CueEnd: 11}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := confirmedTimings(tc.words, tc.hits); got != tc.want {
				t.Fatalf("confirmed = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCatchupExcludesOtherFailures(t *testing.T) {
	w := FailedWord{VideoID: "v", Word: "test", SourceTime: 2}
	r := CensorResult{Enabled: true, Status: "failed", UnconfirmedWords: []FailedWord{w}}
	if len(disputedTimings(r, "v")) != 1 || len(disputedTimings(r, "other")) != 0 {
		t.Fatal("wrong source")
	}
	r.UnalignedWords = []FailedWord{{VideoID: "other", Word: "test", SourceTime: 3}}
	if len(disputedTimings(r, "v")) != 0 {
		t.Fatal("accepted mixed sources")
	}
	r.UnalignedWords = nil
	r.FailedWords = []FailedWord{w}
	if len(disputedTimings(r, "v")) != 0 {
		t.Fatal("accepted placement failure")
	}
	r.FailedWords = nil
	r.AudioVerification = &censor.AudioVerification{}
	if len(disputedTimings(r, "v")) != 0 {
		t.Fatal("accepted post-render failure")
	}
}
