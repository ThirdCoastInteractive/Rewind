package captions

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestRecoverRollingTimingsOriginalEchoes(t *testing.T) {
	raw, err := os.ReadFile("testdata/youtube-auto.vtt")
	if err != nil {
		t.Fatal(err)
	}
	stored := []Cue{
		{Start: 2.47, End: 2.48, Text: "Shot fired. Shot fire."},
		{Start: 3.83, End: 3.84, Text: ">> Just had someone threatening the"},
	}
	got, n, err := RecoverRollingTimings(stored, string(raw))
	if err != nil || n != 2 || len(got) != 2 {
		t.Fatalf("recovered %d: %#v, %v", n, got, err)
	}
	if stored[0].Start != 2.47 || len(stored[0].Words) > 0 ||
		got[0].Start != 0.24 || got[0].End != 2.47 || got[0].Text != stored[0].Text ||
		len(got[0].Words) != 4 || got[0].Words[1].Start != 0.56 ||
		got[1].Start != 2.48 || got[1].End != 3.83 || got[1].Text != stored[1].Text ||
		len(got[1].Words) != 5 || got[1].Words[0].Text != "Just" || got[1].Words[0].SourceMeasured {
		t.Fatalf("unexpected mutation or interval: %#v, %#v", stored, got)
	}
	again, n, err := RecoverRollingTimings(got, string(raw))
	if err != nil || n != 0 || !reflect.DeepEqual(got, again) {
		t.Fatalf("second pass altered timings: %#v, %v", again, err)
	}
}

func TestRecoverRollingTimingsRejectsUncertainMatches(t *testing.T) {
	const source = "WEBVTT\n\n00:01.000 --> 00:02.000\nhello<00:01.500><c> world</c>\n\n00:02.000 --> 00:02.010\nhello world\n\n"
	echo := Cue{Start: 2, End: 2.01, Text: "hello world"}
	for _, tc := range []struct {
		name   string
		stored []Cue
		raw    string
	}{
		{"changed text", []Cue{{Start: 2, End: 2.01, Text: "Hello world"}}, source},
		{"different echo end", []Cue{{Start: 2, End: 2.011, Text: echo.Text}}, source},
		{"different echo start", []Cue{{Start: 2.001, End: 2.01, Text: echo.Text}}, source},
		{"duplicate source", []Cue{echo}, source + source},
		{"duplicate stored", []Cue{echo, echo}, source},
		{"already timed", []Cue{{Start: 2, End: 2.01, Text: echo.Text, Words: []Word{{Text: "world", Start: 2, End: 2.01}}}}, source},
		{"overlap", []Cue{{Start: 0, End: 1.5, Text: "previous"}, echo}, source},
		{"invalid inline time", []Cue{echo}, strings.Replace(source, "01.500", "03.500", 1)},
		{"different source echo", []Cue{echo}, strings.Replace(source, "hello world", "other text", 1)},
		{"partial fragment", []Cue{{Start: 2, End: 2.01, Text: "hello my world"}}, strings.NewReplacer("hello<", "hello my<", "hello world", "hello my world").Replace(source)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, n, err := RecoverRollingTimings(tc.stored, tc.raw)
			if err != nil || n != 0 || !reflect.DeepEqual(got, tc.stored) {
				t.Fatalf("recovered uncertain match: %#v, %v", got, err)
			}
		})
	}
}
