package encode

import (
	"strings"
	"testing"

	"thirdcoast.systems/rewind/pkg/censor"
)

func TestCensorPreflight(t *testing.T) {
	if err := (*censorJob)(nil).preflight(); err != nil {
		t.Fatal(err)
	}
	if err := (&censorJob{}).preflight(); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name   string
		result CensorResult
		want   string
	}{
		{"clean", CensorResult{}, ""},
		{"aligned", CensorResult{WordsAligned: 1, WordsFlagged: 1, Spans: []CensorSpan{{Start: 1, End: 2, SourceMeasured: true}}}, ""},
		{"incomplete count", CensorResult{WordsFlagged: 1}, "0 of 1"},
		{"missing span", CensorResult{WordsFlagged: 1, WordsAligned: 1}, "0 spans"},
		{"fallback", CensorResult{FallbackWords: []string{"word"}}, "1 fallback"},
		{"failure", CensorResult{FailedWords: []FailedWord{{}}}, "placement failed"},
		{"unconfirmed", CensorResult{WordsFlagged: 1, WordsAligned: 1, UnconfirmedWords: []FailedWord{{VideoID: "abc", SourceTime: 42}}}, "source abc 42.000s"},
		{"no timing", CensorResult{UnalignedWords: []FailedWord{{ExportTime: 15}}}, "export 15.000s"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			j := &censorJob{opt: censor.Options{Enabled: true, Mode: "silence"}, result: tt.result}
			err := j.preflight()
			if tt.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) || j.censorResult().Status != "failed" {
				t.Fatalf("err=%v result=%+v", err, j.censorResult())
			}
		})
	}
}

func TestCensorPreflightChecksOnlyFinalOutput(t *testing.T) {
	j := &censorJob{opt: censor.Options{Enabled: true, Mode: "tone"}, trimStart: 4, trimDuration: 2}
	j.absorb(censorPass{Events: []censorEvent{
		{Failed: true, ExportTime: 1, CueEndTime: 4},
		{Span: &censor.Span{Start: 4.1, End: 4.5}, SourceMeasured: true},
		{Span: &censor.Span{Start: 6, End: 6.5}},
	}}, true, 0)
	if err := j.preflight(); err != nil {
		t.Fatal(err)
	}
	j.absorb(censorPass{Events: []censorEvent{{Failed: true, VideoID: "src", ExportTime: 5, CueEndTime: 7}}}, true, 0)
	if err := j.preflight(); err == nil || !strings.Contains(err.Error(), "export 1.000s") {
		t.Fatalf("err=%v", err)
	}
}
