package wordalign

import (
	"context"
	"testing"

	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestMaskedPlaybackMeasuresSpokenTextPreservesSurface(t *testing.T) {
	for _, mask := range []string{"f***ing", "f**king", "f*cking"} {
		t.Run(mask, func(t *testing.T) {
			start, end, score := 1.2, 1.6, .93
			cues := []censor.RichCue{{
				Start: 1, End: 3, Text: mask + "...",
				Words: []censor.RichWord{{Text: mask + "...", Word: mask, Start: &start, End: &end}},
			}}
			s := &SourceMeasurements{directory: t.TempDir(), path: "sample", lang: "en"}
			old := s.playbackTask(cues, 0, cues[0], nil, []int{0})
			if _, err := old.save(unconfirmedWords(cues[0])); err != nil {
				t.Fatal(err)
			}
			old.key += recoverySuffix
			if _, err := old.save(unconfirmedWords(cues[0])); err != nil {
				t.Fatal(err)
			}
			disagree := true
			client := measureFunc(func(req alignment.Request, pad int64) []alignment.Word {
				if req.Text != "fucking..." {
					t.Fatalf("unexpected acoustic input %q", req.Text)
				}
				startUS := int64(1300000)
				if disagree && pad == 500000 {
					startUS += 150000
				}
				return []alignment.Word{{Text: "fucking", StartUS: startUS, EndUS: 1540000, Score: &score}}
			})
			ctx := context.Background()
			if state, err := s.PrimePlayback(ctx, cues, 0, censorOn(), client); state != "unconfirmed" || err != nil {
				t.Fatalf("disagreement: %s, %v", state, err)
			}
			disagree = false
			if state, err := s.PrimePlayback(ctx, cues, 0, censorOn(), client); state != "confirmed" || err != nil {
				t.Fatalf("corroborated: %s, %v", state, err)
			}
			got, pending, err := s.Apply(ctx, cues, 0, censorOn(), false)
			if err != nil || pending || !got.Words[0].SourceMeasured || *got.Words[0].Start != 1.3 {
				t.Fatalf("timing overlay: %+v, pending %v, err %v", got, pending, err)
			}
			for _, c := range []censor.RichCue{cues[0], got} {
				if c.Text != mask+"..." || c.Words[0].Text != mask+"..." || c.Words[0].Word != mask {
					t.Fatalf("display changed: %+v", c)
				}
			}
			if cues[0].Words[0].SourceMeasured || *cues[0].Words[0].Start != 1.2 {
				t.Fatal("stored timing changed")
			}
		})
	}
}

func TestMaskedPlaybackKeepsAmbiguityAndNeighborConflict(t *testing.T) {
	cues := []censor.RichCue{
		{Start: 1, End: 2, Text: "f**k"},
		{Start: 2, End: 3, Text: "fuck f*ck", Words: []censor.RichWord{{Text: "fuck"}, {Text: "f*ck"}}},
	}
	s := &SourceMeasurements{directory: t.TempDir()}
	task := s.playbackTask(cues, 1, cues[1], nil, []int{0, 1})
	task.preparePlaybackText(censorOn())
	if _, _, ok := focusedPhrase(task.cue, 0); ok {
		t.Fatal("two spellings of one word must still count as repeated")
	}
	if !task.neighborConflict("fuck", alignment.Word{StartUS: 2100000, EndUS: 2300000}) {
		t.Fatal("masked neighbor must count as competing evidence")
	}
	if cues[0].Text != "f**k" || cues[1].Words[1].Text != "f*ck" {
		t.Fatal("changed source cues")
	}
}
