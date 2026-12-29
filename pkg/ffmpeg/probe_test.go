package ffmpeg

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestProbeMissingFileDoesNotHideTheReason(t *testing.T) {
	_, err := Probe(context.Background(), filepath.Join(t.TempDir(), "gone.mp4"))
	if err == nil || !strings.Contains(err.Error(), "export file is missing") || strings.Contains(err.Error(), "exit status") {
		t.Fatal(err)
	}
}
