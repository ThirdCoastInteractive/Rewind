package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadCaptionOutputJSONPreservesWordsAndWritesVTT(t *testing.T) {
	dir := t.TempDir()
	jsonPath := filepath.Join(dir, "video.captions.en.json")
	vttPath := filepath.Join(dir, "video.captions.en.vtt")
	input := `{"text":" hello world","segments":[{"start":1.2,"end":2.1,"text":" hello world","words":[{"word":" hello","start":1.2,"end":1.6,"probability":0.91},{"word":" world","start":1.6,"end":2.1,"probability":0.88}]}]}`
	if err := os.WriteFile(jsonPath, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	doc, err := readCaptionOutput(jsonPath, vttPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Cues) != 1 || len(doc.Cues[0].Words) != 2 {
		t.Fatalf("JSON cues = %#v", doc.Cues)
	}
	vtt, err := os.ReadFile(vttPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(vtt), "WEBVTT") || !strings.Contains(string(vtt), "hello world") {
		t.Fatalf("sidecar VTT = %q", vtt)
	}
}
