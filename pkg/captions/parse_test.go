package captions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStoredTranscriptCanRestoreVTTFile(t *testing.T) {
	cuesJSON := []byte(`[{"start":1.25,"end":2.5,"text":"Redbar is watching."}]`)
	cues, err := CuesFromStoredTranscript(cuesJSON, "")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "video.captions.en.vtt")
	if err := WriteVTTFile(path, cues); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := string(raw)
	if !strings.Contains(got, "00:00:01.250 --> 00:00:02.500") || !strings.Contains(got, "Redbar is watching.") {
		t.Fatalf("unexpected VTT: %q", got)
	}
}

func TestParseYouTubeAuto(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "youtube-auto.vtt"))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := ParseString(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	if !doc.Dirty {
		t.Fatal("expected dirty YouTube auto-captions")
	}
	if len(doc.Cues) != 2 {
		t.Fatalf("cues = %#v (len %d), want 2 committed lines", doc.Cues, len(doc.Cues))
	}
	if !doc.Rolling || doc.Cues[0].Start != .24 || doc.Cues[0].End != 2.47 ||
		len(doc.Cues[0].Words) != 4 || doc.Cues[0].Words[1].Text != "fired." || doc.Cues[0].Words[1].Start != .56 || doc.Cues[0].Words[1].End != .88 ||
		len(doc.Cues[1].Words) != 5 || doc.Cues[1].Words[0].Text != "Just" {
		t.Fatalf("lost inline timings or used the display echo: %#v", doc)
	}
	if doc.Cues[0].Text != "Shot fired. Shot fire." {
		t.Errorf("cue0 = %q", doc.Cues[0].Text)
	}
	if doc.Cues[1].Text != ">> Just had someone threatening the" {
		t.Errorf("cue1 = %q", doc.Cues[1].Text)
	}
	for _, c := range doc.Cues {
		if strings.Contains(c.Text, "<") || strings.Contains(c.Text, "&gt;") {
			t.Errorf("markup leaked: %q", c.Text)
		}
	}
	blob := PlainText(doc.Cues)
	if strings.Count(blob, "Shot fired") != 1 {
		t.Errorf("expected rolling window collapsed, got %q", blob)
	}
}

func TestParseWhisperClean(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "whisper-clean.vtt"))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := ParseString(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Cues) != 3 {
		t.Fatalf("cues = %#v", doc.Cues)
	}
	if doc.Cues[1].Text != "Windows are open" {
		t.Errorf("cue1 = %q", doc.Cues[1].Text)
	}
}

func TestParseStyleNoteDedup(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "style-note.vtt"))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := ParseString(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Cues) != 1 {
		t.Fatalf("expected consecutive duplicate collapsed, got %#v", doc.Cues)
	}
	if doc.Cues[0].Text != "Hello world" {
		t.Errorf("text = %q", doc.Cues[0].Text)
	}
	if doc.Cues[0].End < 3 {
		t.Errorf("dedup should extend end, got %v", doc.Cues[0].End)
	}
}

func TestParseEmpty(t *testing.T) {
	doc, err := ParseString("WEBVTT\n\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Cues) != 0 {
		t.Fatalf("got %#v", doc.Cues)
	}
}

func TestLangFromFilename(t *testing.T) {
	cases := map[string]string{
		"abc.captions.en.vtt":     "en",
		"abc.captions.en-US.vtt":  "en-us",
		"abc.captions.und.vtt":    "und",
		"abc.captions.video.vtt":  "und",
		"abc.captions.en.src.vtt": "en",
		"something.en.vtt":        "en",
		"rumble.en-auto.vtt":      "en",
		"abc.en.auto.vtt":         "en",
		"nope.vtt":                "und",
	}
	for in, want := range cases {
		if got := LangFromFilename(in); got != want {
			t.Errorf("LangFromFilename(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLooksDirty(t *testing.T) {
	if !LooksDirty([]byte("align:start position:0%\nhello")) {
		t.Fatal("settings should look dirty")
	}
	if LooksDirty([]byte("WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nHello\n")) {
		t.Fatal("clean VTT should not look dirty")
	}
}

func TestWriteRoundTrip(t *testing.T) {
	doc, err := ParseString("WEBVTT\n\n00:00:01.000 --> 00:00:02.500\nHello there\n")
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	if err := WriteVTT(&b, doc.Cues); err != nil {
		t.Fatal(err)
	}
	again, err := ParseString(b.String())
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Cues) != 1 || again.Cues[0].Text != "Hello there" {
		t.Fatalf("roundtrip = %#v", again.Cues)
	}
}

func TestMixedWebVTTKeepsTimedAndPlainCues(t *testing.T) {
	doc, err := ParseString("WEBVTT\n\n00:00.000 --> 00:02.000\n<c.red>two words</c><00:01.000><c> left</c>\n\n00:02.100 --> 00:03.000\nplain\n\n00:03.000 --> 00:04.000\nbad<00:05.000> clock\n")
	if err != nil || doc.Rolling || len(doc.Cues) != 3 {
		t.Fatalf("%#v err=%v", doc, err)
	}
	c := doc.Cues[0]
	if c.Text != "two words left" || len(c.Words) != 1 || c.Words[0].Text != "left" || c.Words[0].Start != 1 || c.Words[0].End != 2 || c.Words[0].SourceMeasured {
		t.Fatalf("unexpected word intervals: %#v", c)
	}
	if len(doc.Cues[1].Words) != 0 || len(doc.Cues[2].Words) != 0 || doc.Cues[2].Text != "bad clock" {
		t.Fatalf("invalid or missing timestamps should preserve text only: %#v", doc.Cues)
	}
}

func TestCleanFilePreservesRollingWordSourceOnReimport(t *testing.T) {
	path := filepath.Join(t.TempDir(), "video.en.vtt")
	raw, err := os.ReadFile(filepath.Join("testdata", "youtube-auto.vtt"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		doc, err := CleanFile(path)
		if err != nil || !doc.Rolling || len(doc.Cues) != 2 || len(doc.Cues[0].Words) != 4 {
			t.Fatalf("pass %d: %#v %v", i, doc, err)
		}
	}
	if err := WriteVTTFile(path, []Cue{{Start: 1, End: 3, Text: "human change"}}); err != nil {
		t.Fatal(err)
	}
	doc, err := CleanFile(path)
	if err != nil || doc.Rolling || len(doc.Cues) != 1 || doc.Cues[0].Text != "human change" || len(doc.Cues[0].Words) != 0 {
		t.Fatalf("stale source replaced newer file: %#v %v", doc, err)
	}
}

func TestRollingDisplayEchoDoesNotDropUniqueUpperLine(t *testing.T) {
	doc, err := ParseString("WEBVTT\n\n00:01.000 --> 00:02.000\nKeep me\nnew<00:01.500> words\n\n00:02.000 --> 00:02.010\nnew words\n")
	if err != nil || len(doc.Cues) != 1 || doc.Cues[0].Text != "Keep me new words" {
		t.Fatalf("%#v %v", doc, err)
	}
}
