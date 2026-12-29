package ingest

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
)

func TestPausedArchiveAutomaticAnalysisDoesNotEnqueue(t *testing.T) {
	ctx := runtimecfg.WithSnapshot(context.Background(), runtimecfg.Snapshot{"ml.paused": true})
	id := pgtype.UUID{Valid: true}
	// No connection: these producers must return before reading or queueing ML work.
	enqueueArchivedAnalysis(ctx, db.New(nil), id, "archive.mp4")
	enqueueLiveCaptureFollowOn(ctx, db.New(nil), id, "archive.mp4")
}
