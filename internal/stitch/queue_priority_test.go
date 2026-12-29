package stitch

import (
	"os"
	"strings"
	"testing"
)

func TestQueueRenderStoresPriorityBeforeCommit(t *testing.T) {
	body, err := os.ReadFile("render_jobs.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	start := strings.Index(text, "func (s *Store) queueRender(")
	end := strings.Index(text, "func renderRequestHash(")
	if start < 0 || end < start {
		t.Fatal("queueRender missing")
	}
	fn := text[start:end]
	priority := strings.LastIndex(fn, "queuePriority(")
	commit := strings.LastIndex(fn, "tx.Commit(")
	if priority < 0 || commit < 0 || priority > commit {
		t.Fatal("priority is stored after the insert commits")
	}
	if strings.Contains(fn, "waiting_alignment") {
		t.Fatal(fn)
	}
}
