package db

import (
	"strings"
	"testing"
)

func TestRecoverStuckIngestKeysOnHeartbeat(t *testing.T) {
	if !strings.Contains(recoverStuckIngestJobs, "updated_at < NOW() - INTERVAL '5 minutes'") {
		t.Fatal(recoverStuckIngestJobs)
	}
	if strings.Contains(recoverStuckIngestJobs, "attempts") {
		t.Fatal("recovery must not change attempts")
	}
	if !strings.Contains(enqueueAssetRegenerationJob, "ON CONFLICT (video_id, scope_key)") {
		t.Fatal("asset enqueue must use the one-active index")
	}
	if !strings.Contains(heartbeatIngestJob, "progress") {
		t.Fatal("heartbeat must store progress")
	}
}
