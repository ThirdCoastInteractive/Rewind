package components

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestTranscriptCueStyleStoredColorWinsOverSwatch(t *testing.T) {
	cue := TranscriptCue{
		PrimarySpeaker: "speaker_0",
		SpeakerColor:   "  #FF00AA  ",
		Speakers:       []SpeakerBadge{{Speaker: "other"}},
	}
	got := TranscriptCueStyle(cue)
	if got != "border-left:4px solid #FF00AA" {
		t.Fatalf("stored color got %q", got)
	}
	if swatch := SpeakerSwatch("speaker_0"); swatch != "#FF00AA" && strings.Contains(got, swatch) {
		t.Fatalf("swatch %s won: %s", swatch, got)
	}
}

func TestTranscriptCueStyleSwatchWhenColorIsNotHex(t *testing.T) {
	swatch := SpeakerSwatch("speaker_0")
	want := "border-left:4px solid " + swatch
	for _, color := range []string{"", "red", "#fff", "#ff00aa88", "#ff00aa;background:url(x)", "ff00aa", "#gg0000", " #ff00aa; "} {
		cue := TranscriptCue{PrimarySpeaker: "speaker_0", SpeakerColor: color}
		if got := TranscriptCueStyle(cue); got != want {
			t.Fatalf("color %q got %q want %q", color, got, want)
		}
	}
	noPrimary := TranscriptCue{SpeakerColor: "not-a-color", Speakers: []SpeakerBadge{{Speaker: "guest"}}}
	if got := TranscriptCueStyle(noPrimary); got != "border-left:4px solid "+SpeakerSwatch("guest") {
		t.Fatalf("fallback swatch %q", got)
	}
	if got := TranscriptCueStyle(TranscriptCue{Text: "quiet"}); got != "" {
		t.Fatalf("empty cue painted %q", got)
	}
}

func TestTranscriptCueNameColorUsesStoredHex(t *testing.T) {
	cue := TranscriptCue{Start: 1, End: 2, Text: "hello", PrimarySpeaker: "speaker_9", SpeakerColor: "#ff00aa"}
	if got := transcriptNameColor(cue); got != "#ff00aa" {
		t.Fatalf("name color %q", got)
	}
	var out bytes.Buffer
	if err := TranscriptCueRow(cue).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	if !strings.Contains(html, "#ff00aa") {
		t.Fatalf("rendered cue dropped stored color: %s", html)
	}
	if swatch := SpeakerSwatch("speaker_9"); swatch != "#ff00aa" && strings.Contains(html, swatch) {
		t.Fatalf("rendered swatch %s: %s", swatch, html)
	}
	plain := cue
	plain.SpeakerColor = "blue"
	if transcriptNameColor(plain) != SpeakerSwatch("speaker_9") {
		t.Fatal("unsafe name color did not use the swatch")
	}
}
