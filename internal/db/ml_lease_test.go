package db

import (
	"strings"
	"testing"
	"time"
)

func TestRequeueOrphanedMLJobSQL(t *testing.T) {
	if MLLeaseTTL != 15*time.Minute {
		t.Fatalf("MLLeaseTTL = %s, RecoverStuckMLJobs uses 15 minutes", MLLeaseTTL)
	}
	if !strings.Contains(recoverStuckMLJobs, "15 minutes") {
		t.Fatal("RecoverStuckMLJobs window drifted")
	}
	if !strings.Contains(requeueOrphanedMLJob, "NOT EXISTS") || !strings.Contains(requeueOrphanedMLJob, "'diarize'") {
		t.Fatal(requeueOrphanedMLJob)
	}
	if strings.Contains(requeueOrphanedMLJob, "attempts") {
		t.Fatal("orphan requeue must not change attempts")
	}
	if !strings.Contains(requeueOrphanedMLJob, "locked_by = $3") || !strings.Contains(requeueOrphanedMLJob, "IS NOT DISTINCT FROM $4") {
		t.Fatal("requeue must match the lease it read")
	}
	if !strings.Contains(markLostMLLeaseQuery, "status = 'processing'") {
		t.Fatal(markLostMLLeaseQuery)
	}
}
