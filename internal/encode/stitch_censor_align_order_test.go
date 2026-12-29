package encode

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestExportAlignsCensorAfterJobExists(t *testing.T) {
	queue := sqlBetween(readStitchSource(t, filepath.Join("..", "stitch", "render_jobs.go")), "func (s *Store) queueRender", "func renderRequestHash")
	if strings.Contains(queue, "recoverMissingCensorCueTimings") || strings.Contains(queue, "AlignExportCensorCues") {
		t.Fatal("queueRender still aligns censor cues before the job insert")
	}
	process := sqlBetween(readStitchSource(t, "stitch.go"), "func processStitch(", "func processStitchBody(")
	if strings.Contains(process, "alignQueuedExportCensor(") || strings.Contains(process, "AlignExportCensorCues") {
		t.Fatal("export worker still realigns stored word times")
	}
}
