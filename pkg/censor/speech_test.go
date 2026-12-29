package censor

import (
	"context"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/captions"
)

func TestSpeechLevelsAgreeOnAudioAndSubtitles(t *testing.T) {
	const text = "damn shit fuck faggot WTF"
	cue := RichCue{Text: text, End: 5}
	plain := captions.Cue{Text: text, End: 5}
	for i, word := range strings.Fields(text) {
		start, end := float64(i), float64(i)+0.3
		cue.Words = append(cue.Words, RichWord{Text: word, Start: &start, End: &end})
		plain.Words = append(plain.Words, captions.Word{Text: word, Start: start, End: end})
	}
	for _, tc := range []struct {
		name           string
		moderate, mild bool
		masked         string
		indexes        []int
	}{
		{"default", false, false, "damn shit **** ****** WTF", []int{2, 3}},
		{"moderate", true, false, "damn **** **** ****** ***", []int{1, 2, 3, 4}},
		{"mild includes moderate", false, true, "**** **** **** ****** ***", []int{0, 1, 2, 3, 4}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := Options{Enabled: true, Moderate: tc.moderate, Mild: tc.mild}
			if got := MaskText(text, o); got != tc.masked {
				t.Fatalf("masked %q, want %q", got, tc.masked)
			}
			hits := WordHits([]RichCue{cue}, o)
			spans := Find([]captions.Cue{plain}, o)
			if len(hits) != len(tc.indexes) || len(spans) != len(tc.indexes) {
				t.Fatalf("hits %+v spans %+v", hits, spans)
			}
			for i, index := range tc.indexes {
				w := cue.Words[index]
				if !hits[i].Aligned || hits[i].Word != w.Text || hits[i].Start != *w.Start || hits[i].End != *w.End || spans[i].Start != *w.Start || spans[i].End != *w.End {
					t.Errorf("want %q at %v, got %+v and %+v", w.Text, *w.Start, hits[i], spans[i])
				}
			}
		})
	}
}

func TestDefaultSpeechBoundariesAndOverrides(t *testing.T) {
	settings := runtimecfg.Defaults()
	settings["censor.enabled"] = true
	o := FromRuntime(runtimecfg.WithSnapshot(context.Background(), settings))
	const clear = "hell damn bitch douchebag asshole shit sh!t bullshit Dick ass WTF STFU spices spiced spicing spicy cumin class fed ner"
	if got := MaskText(clear, o); got != clear {
		t.Errorf("unexpected default mask %q", got)
	}
	for _, word := range []string{"FUCK", "f**king", "mother-fucker", "fuckin’", "f***ed", "n***er", "fa**ot", "retards"} {
		if got := MaskText(word, o); got == word {
			t.Errorf("missed %q", word)
		}
	}
	o.Allow = "fuck, shit"
	o.Extra = "shit, hell"
	if got := MaskText("f*ck fucking shit hell", o); got != "f*ck fucking shit ****" {
		t.Fatalf("override mismatch %q", got)
	}
	settings["censor.moderate"] = true
	strict := FromRuntime(runtimecfg.WithSnapshot(context.Background(), settings))
	if MaskText("shit damn", strict) != "**** damn" || strict.Tag() == (Options{Enabled: true, PadMS: 50}).Tag() {
		t.Fatal("moderate setting did not reach the export or change its variant")
	}
}

func TestOptionalWordsSurviveOtherEdits(t *testing.T) {
	extra, allow, err := EditLexicon("damn", "", "add", "shit")
	if err != nil {
		t.Fatal(err)
	}
	extra, allow, err = EditLexicon(extra, allow, "add", "custom")
	if err != nil {
		t.Fatal(err)
	}
	o := Options{Enabled: true, Extra: extra, Allow: allow}
	if got := MaskText("damn shit custom bitch", o); got != "**** **** ****** bitch" {
		t.Fatalf("unexpected selection %q", got)
	}
	for _, entry := range Catalog(o) {
		if entry.Active != (MaskText(entry.Word, o) != entry.Word) {
			t.Errorf("catalog mismatch %+v", entry)
		}
	}
}
