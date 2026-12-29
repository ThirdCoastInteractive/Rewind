package db

import (
	"strings"
	"testing"
)

func TestHigherPriorityMLPeerOnlyYieldsToReadyQueuedJobs(t *testing.T) {
	if !strings.Contains(higherPriorityMLPeer, "j.status = 'queued'") {
		t.Fatalf("yield query must be queued only: %s", higherPriorityMLPeer)
	}
	if strings.Contains(higherPriorityMLPeer, "retry_wait") {
		t.Fatal("retry_wait is not a yield target")
	}
	if !strings.Contains(higherPriorityMLPeer, "rewind_ml_dependencies_ready(j.video_id, j.kind, j.input_hash)") {
		t.Fatalf("yield query must require stored dependencies: %s", higherPriorityMLPeer)
	}
}
