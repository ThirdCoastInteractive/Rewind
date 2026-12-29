package templates

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestStitchWorkspaceProjectMetaSource(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("test file path unavailable")
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(file), "stitch_workspace.templ"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	for _, want := range []string{
		"StitchYouTubeMetadata(projectID, snapshot, readOnly)",
		"@StitchSafeZonePanel(projectID)",
		`data-action="j-cut"`,
		`data-action="l-cut"`,
		`data-action="bleep-playhead"`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("stitch_workspace.templ missing %q", want)
		}
	}
}
