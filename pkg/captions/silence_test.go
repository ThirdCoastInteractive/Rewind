package captions

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSilencePlaceholder(t *testing.T) {
	for _, text := range []string{"[no audio]", "(no audio)", " [BLANK_AUDIO] ", "[silence]", "NO AUDIO"} {
		if !IsSilencePlaceholder(text) {
			t.Fatalf("%q should be a silence placeholder", text)
		}
	}
	for _, text := range []string{"[Music]", "hello", "[no audio] hello", ""} {
		if IsSilencePlaceholder(text) {
			t.Fatalf("%q should be speech or empty", text)
		}
	}
	cues := []Cue{{Start: 0, End: 1200, Text: "[no audio]"}}
	if !SilenceOnly(cues) {
		t.Fatal("expected silence-only cues")
	}
	mixed := append(cues, Cue{Start: 1200, End: 1204, Text: "welcome back"})
	if SilenceOnly(mixed) {
		t.Fatal("speech cue counted as silence-only")
	}
	kept := DropSilence(mixed)
	if len(kept) != 1 || kept[0].Text != "welcome back" {
		t.Fatalf("drop: %+v", kept)
	}
	if TranscriptHasSpeech("[no audio]", nil) {
		t.Fatal("placeholder text counted as speech")
	}
	if !TranscriptHasSpeech("welcome back", nil) {
		t.Fatal("plain speech was dropped")
	}
}

func TestFileIsSilenceOnly(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "captions.en.vtt")
	body := "WEBVTT\n\n00:00:00.000 --> 00:20:00.000\n[no audio]\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if !FileIsSilenceOnly(path) {
		t.Fatal("placeholder vtt was accepted as speech")
	}
	if FileIsSilenceOnly(filepath.Join(dir, "missing.vtt")) {
		t.Fatal("missing file counted as silence-only")
	}
}
