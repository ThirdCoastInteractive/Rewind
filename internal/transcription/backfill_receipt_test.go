package transcription

import (
	"errors"
	"testing"
)

func TestNoteAlignEnqueueKeepsTheFailure(t *testing.T) {
	ok := noteAlignEnqueue(BackfillItem{VideoID: "v", Status: "needs_word_timings"}, "job-1", nil)
	if ok.Status != "queued" || ok.JobID != "job-1" || ok.Error != "" {
		t.Fatalf("%#v", ok)
	}
	failed := noteAlignEnqueue(BackfillItem{VideoID: "v", Status: "needs_word_timings"}, "", errors.New("constraint"))
	if failed.Status != "error" || failed.JobID != "" || failed.Error != "constraint" {
		t.Fatalf("%#v", failed)
	}
	empty := noteAlignEnqueue(BackfillItem{VideoID: "v"}, "  ", nil)
	if empty.Status != "error" || empty.Error == "" {
		t.Fatalf("%#v", empty)
	}
}
