package main

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadCaptionOutputSilentJSONIsNoSpeech(t *testing.T) {
	for _, body := range []string{`{}`, `{"segments":[]}`, `{"text":""}`} {
		dir := t.TempDir()
		jsonPath := filepath.Join(dir, "slice.json")
		vttPath := filepath.Join(dir, "slice.vtt")
		if err := os.WriteFile(jsonPath, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		doc, err := readCaptionOutput(jsonPath, vttPath)
		if err != nil || doc == nil || len(doc.Cues) != 0 {
			t.Fatalf("%s doc=%#v err=%v", body, doc, err)
		}
		if _, statErr := os.Stat(vttPath); !os.IsNotExist(statErr) {
			t.Fatalf("%s wrote a caption sidecar", body)
		}
	}
}

func TestReadCaptionOutputErrorJSONFailsAndLogs(t *testing.T) {
	dir := t.TempDir()
	jsonPath := filepath.Join(dir, "slice.json")
	body := `{"error":"decoder exploded","tokens":[1,2,3],"path":"C:/secret/token.wav"}`
	if err := os.WriteFile(jsonPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	_, err := readCaptionOutput(jsonPath, filepath.Join(dir, "slice.vtt"))
	if err == nil || !strings.Contains(err.Error(), "decoder exploded") {
		t.Fatalf("err = %v", err)
	}
	logText := buf.String()
	if !strings.Contains(logText, "decoder exploded") || !strings.Contains(logText, "keys") {
		t.Fatalf("log = %s", logText)
	}
	if strings.Contains(logText, "[1,2,3]") || strings.Contains(logText, "C:/secret") || strings.Contains(logText, jsonPath) {
		t.Fatalf("log leaked secrets or path: %s", logText)
	}
	preview := whisperLogPreview([]byte(strings.Repeat("a", 800)), 512)
	if len(preview) > 512 {
		t.Fatalf("preview len = %d", len(preview))
	}
}
