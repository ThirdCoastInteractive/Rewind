package transcription

import (
	"errors"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestRejectUnsafeReplacement(t *testing.T) {
	sorry := repeatCue("I'm sorry.", 7)
	sorry = append(sorry, captions.Cue{Start: 7, End: 8, Text: "still here"}, captions.Cue{Start: 8, End: 9, Text: "one more"})
	if err := RejectUnsafeReplacement(nil, sorry, 0, 0); err == nil || !strings.Contains(err.Error(), "i'm sorry") {
		t.Fatalf("sorry loop: %v", err)
	}
	longSorry := repeatCue("I'm sorry.", 35)
	longSorry = append(longSorry, captions.Cue{Text: "a"}, captions.Cue{Text: "b"}, captions.Cue{Text: "c"})
	if err := RejectUnsafeReplacement(nil, longSorry, 0, 0); err == nil || !strings.Contains(err.Error(), "i'm sorry") {
		t.Fatalf("long sorry loop: %v", err)
	}
	slow := repeatCue("I didn't respond quick enough.", 4)
	if err := RejectUnsafeReplacement(nil, slow, 0, 0); err == nil || !strings.Contains(err.Error(), "respond quick enough") {
		t.Fatalf("slow loop: %v", err)
	}
	if err := RejectUnsafeReplacement(nil, nil, 0, 10); err == nil || !strings.Contains(err.Error(), "no speech") {
		t.Fatalf("empty: %v", err)
	}

	previous := []captions.Cue{{Start: 1, End: 4, Text: "that shithole dumbass bitch left"}}
	if err := RejectUnsafeReplacement(previous, []captions.Cue{{Start: 1, End: 2, Text: "I'm sorry."}}, 0, 10); err == nil || !strings.Contains(err.Error(), "erased flagged word") {
		t.Fatalf("erased flags: %v", err)
	}
	kept := []captions.Cue{{Start: 1, End: 4, Text: "that shithole dumbass bitch stayed"}}
	if err := RejectUnsafeReplacement(previous, kept, 0, 10); err != nil {
		t.Fatalf("kept flags: %v", err)
	}

	var words []string
	for i := 0; i < 25; i++ {
		words = append(words, "word")
	}
	collapsedFrom := []captions.Cue{{Start: 0, End: 20, Text: strings.Join(words, " ")}}
	if err := RejectUnsafeReplacement(collapsedFrom, []captions.Cue{{Start: 0, End: 1, Text: "hi"}}, 0, 30); err == nil || !strings.Contains(err.Error(), "collapsed") {
		t.Fatalf("collapsed: %v", err)
	}

	outside := []captions.Cue{
		{Start: 0, End: 10, Text: strings.Join(words, " ")},
		{Start: 100, End: 102, Text: "he said fuck"},
	}
	if err := RejectUnsafeReplacement(outside, []captions.Cue{{Start: 100, End: 102, Text: "he said fuck again"}}, 90, 110); err != nil {
		t.Fatalf("range window counted cues outside it: %v", err)
	}
	if err := RejectUnsafeReplacement(outside, []captions.Cue{{Start: 100, End: 102, Text: "he said nothing"}}, 90, 110); err == nil || !strings.Contains(err.Error(), "erased flagged word") {
		t.Fatalf("range erase: %v", err)
	}
}

func TestRepairCountsMaskedAndSpokenFlagsTogether(t *testing.T) {
	cue := func(text string) []captions.Cue { return []captions.Cue{{Start: 1, End: 3, Text: text}} }
	before := cue("what the f**k and what the fuck")
	if err := RejectUnsafeReplacement(before, cue("what the fuck and what the fuck"), 1, 3); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"what the fuck", "what the f**k", "what the fuck and what the fucking"} {
		if err := RejectUnsafeReplacement(before, cue(text), 1, 3); !errors.Is(err, ErrErasedFlag) {
			t.Fatalf("accepted missing occurrence: %q err=%v", text, err)
		}
	}
}

func repeatCue(text string, n int) []captions.Cue {
	out := make([]captions.Cue, n)
	for i := range out {
		out[i] = captions.Cue{Start: float64(i), End: float64(i) + 0.8, Text: text}
	}
	return out
}

func TestRepairKeepsWordsFlaggedByAnyWaitingExport(t *testing.T) {
	before := []captions.Cue{{Start: 1, End: 3, Text: "one kumquat please"}}
	after := []captions.Cue{{Start: 1, End: 3, Text: "one fruit please"}}
	if err := RejectUnsafeReplacement(before, after, 1, 3); err != nil {
		t.Fatal(err)
	}
	options := []censor.Options{{Enabled: true, Extra: "mango"}, {Enabled: true, Extra: "kumquat"}}
	if err := RejectUnsafeReplacement(before, after, 1, 3, options...); !errors.Is(err, ErrErasedFlag) {
		t.Fatalf("lost a word flagged by the second export: %v", err)
	}
}
