package encode

import (
	"context"
	"testing"
)

func TestExportVisualCheckPreservesMissingEvidence(t *testing.T) {
	for _, status := range []string{"passed", "failed", "unchecked"} {
		started, release := make(chan struct{}), make(chan struct{})
		v := startExportVisualCheck(context.Background(), func(context.Context) map[string]any {
			close(started)
			<-release
			return map[string]any{"status": status, "samples_required": 65}
		})
		<-started
		select {
		case <-v.done:
			t.Fatal("completed before evidence was available")
		default:
		}
		close(release)
		result := v.wait()
		if result["status"] != status || result["samples_required"] != 65 {
			t.Fatalf("changed evidence: %v", result)
		}
		v.close()
	}
}

func TestExportVisualCheckCancellationJoinsWork(t *testing.T) {
	v := startExportVisualCheck(context.Background(), func(ctx context.Context) map[string]any {
		<-ctx.Done()
		return map[string]any{"status": "unchecked"}
	})
	v.close()
	if v.wait()["status"] != "unchecked" {
		t.Fatal("cancelled check passed")
	}
}
