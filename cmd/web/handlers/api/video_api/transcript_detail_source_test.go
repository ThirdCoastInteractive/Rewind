package video_api

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestTranscriptDetailTemplateOmitsCueRange locks the watch page template:
// the transcript panel is a loading shell, not a server range over every cue.
func TestTranscriptDetailTemplateOmitsCueRange(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	path := filepath.Join(filepath.Dir(file), "..", "..", "..", "templates", "video_detail.templ")
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	src := string(body)
	const start = `data-show="$videoPanelTab == 'transcript'"`
	const end = `data-show="$videoPanelTab == 'audio'"`
	from := strings.Index(src, start)
	if from < 0 {
		t.Fatal("transcript panel marker missing")
	}
	rest := src[from+len(start):]
	to := strings.Index(rest, end)
	if to < 0 {
		t.Fatal("audio panel marker missing after transcript panel")
	}
	panel := rest[:to]
	if strings.Contains(panel, "for _, cue := range") {
		t.Fatal("transcript panel ranges over cues in the first HTML")
	}
	if !strings.Contains(panel, "Loading…") || !strings.Contains(panel, "/transcript/index") {
		t.Fatal("transcript panel is not a deferred index shell")
	}
}
