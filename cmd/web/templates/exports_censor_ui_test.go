package templates

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestExportsCensorUISource(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	src, err := os.ReadFile(filepath.Join(filepath.Dir(file), "exports_queue.templ"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)
	const hint = "Lower number renders first: 1 = top of the queue, 900 = bottom."
	if !strings.Contains(text, hint) {
		t.Fatalf("missing priority hint %q", hint)
	}
	if !strings.Contains(text, "Re-export with censor") {
		t.Fatal("missing Re-export with censor")
	}
	if strings.Contains(text, "Align censored words") || strings.Contains(text, "/exports/censor-align") {
		t.Fatal("obsolete alignment action remains in the exports UI")
	}
	if strings.Contains(text, "words_cue_fallback") || strings.Contains(text, "WordsCueFallback") || strings.Contains(text, "WordsSkipped") || strings.Contains(text, "VideosWithoutTranscript") {
		t.Fatal("cue-fallback censor fields still rendered")
	}
	if !strings.Contains(text, "NeedsReexport") {
		t.Fatal("NeedsReexport is missing")
	}
}
