package censor

import (
	"strings"
	"testing"
)

func TestAlignOnlySpeechInMusicCaptions(t *testing.T) {
	for _, text := range []string{"*Singing*", "[music playing]", "(laughs)", "♪ ♪", "."} {
		if CueNeedsAlignment(RichCue{Text: text, End: 10}, Options{}) {
			t.Errorf("trying to force-align %q", text)
		}
	}
	for _, text := range []string{"singing", "♪ hello ♪", "[music playing] hello", "*Singing* hello", "(laughs) hello", "[spoken words]"} {
		if !CueNeedsAlignment(RichCue{Text: text, End: 10}, Options{}) {
			t.Errorf("missed speech %q", text)
		}
	}
}

func TestFormatGapsNamesOccurrences(t *testing.T) {
	if FormatGaps(nil) != "" {
		t.Fatal("empty")
	}
	text := FormatGaps([]Gap{
		{VideoID: "v1", CueStart: 1.5, CueEnd: 1.8, Token: "fuck", Occurrence: 1},
		{VideoID: "v1", CueStart: 1.5, CueEnd: 1.8, Token: "fuck", Occurrence: 2},
		{VideoID: "v2", CueStart: 3, CueEnd: 3.2, Token: "shit", Occurrence: 1},
		{VideoID: "v2", CueStart: 9, CueEnd: 9.2, Token: "ass", Occurrence: 1},
	})
	for _, want := range []string{`occurrence 1`, `token "fuck"`, `occurrence 2`, "1 more"} {
		if !strings.Contains(text, want) {
			t.Fatalf("%q missing %s", text, want)
		}
	}
	if strings.Contains(text, "ass") {
		t.Fatalf("fourth gap leaked into %q", text)
	}
}
