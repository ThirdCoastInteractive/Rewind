package transcription

import (
	"fmt"
	"math"
	"strconv"
	"testing"
)

func TestTranscriptFinished(t *testing.T) {
	speech := []byte(`[{"start":0,"end":12,"text":"welcome back"}]`)
	silence := []byte(`[{"start":0,"end":12,"text":"[no audio]"}]`)
	long := float64(LongFileSeconds) + 120
	cueAt := func(end float64) []byte {
		return []byte(fmt.Sprintf(`[{"start":0,"end":%s,"text":"welcome back"}]`, strconv.FormatFloat(end, 'f', -1, 64)))
	}

	cases := []struct {
		name     string
		duration float64
		coverage []byte
		cues     []byte
		want     bool
	}{
		{name: "infinite duration", duration: math.Inf(1), cues: speech},
		{name: "out of range speech with silence", duration: 120, cues: []byte(`[{"start":0,"end":120,"text":"[silence]"},{"start":200,"end":300,"text":"outside"}]`)},
		{name: "nan duration", duration: math.NaN(), cues: speech},
		{name: "zero duration", duration: 0, cues: speech},
		{name: "negative duration", duration: -4, cues: speech},
		{name: "short sparse transcript with empty coverage", duration: 120, cues: speech},
		{name: "short sparse transcript with null coverage", duration: 120, coverage: []byte("null"), cues: speech},
		{name: "short file silence is not finished", duration: 120, cues: silence},
		{name: "speech with silence coverage", duration: 120, cues: []byte(`[{"start":0,"end":6,"text":"hello"},{"start":6,"end":120,"text":"[silence]"}]`), want: true},
		{name: "invalid coverage", duration: 120, coverage: []byte(`{"nope":true}`), cues: speech},
		{name: "long file with speech empty coverage last cue far from the end", duration: long, cues: speech},
		{name: "long file whose last cue reaches the end", duration: long, cues: cueAt(long), want: true},
		{name: "long file cue ends one second before the end", duration: long, cues: cueAt(long - 1), want: true},
		{name: "long file cue ends within the end slack", duration: long, cues: cueAt(long - 2), want: true},
		{name: "long transcript over 95 percent without reaching end slack", duration: long, cues: cueAt(long - EndSlackSeconds - 1), want: true},
		{name: "long file unparsed cues", duration: long, cues: []byte(`not-json`)},
		{name: "gap in coverage", duration: 1000, coverage: []byte(`[[0,100],[200,1000]]`)},
		{name: "coverage from 0 through duration-0.5", duration: 1000, coverage: []byte(`[[0,999.5]]`), want: true},
		{name: "coverage from 0 through duration-1", duration: 1000, coverage: []byte(`[[0,999]]`), want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := TranscriptFinished(tc.duration, tc.coverage, tc.cues); got != tc.want {
				t.Fatalf("TranscriptFinished() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestTranscriptFinishedWithThresholdMergesAndClipsCues(t *testing.T) {
	cues := []byte(`[{"start":-20,"end":60,"text":"a"},{"start":40,"end":96,"text":"b"},{"start":200,"end":1000,"text":"outside"}]`)
	if !TranscriptFinishedWithThreshold(100, []byte("[]"), cues, 0.95) {
		t.Fatal("overlapping cues clipped to the video should cover the full duration")
	}
	if TranscriptFinishedWithThreshold(100, nil, []byte(`[{"start":0,"end":5,"text":"sparse"}]`), 1.01) {
		t.Fatal("invalid threshold should fall back to default, with sparse actual coverage incomplete")
	}
}
