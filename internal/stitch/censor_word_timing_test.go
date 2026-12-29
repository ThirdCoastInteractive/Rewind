package stitch

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestQueueCensorWordTimingSkipsWithoutDatabase(t *testing.T) {
	if err := QueueCensorWordTiming(context.Background(), nil, pgtype.UUID{}, pgtype.UUID{}, "video"); err != nil {
		t.Fatal(err)
	}
}

func TestRunCensorWordTimingJobRequiresStore(t *testing.T) {
	if _, err := RunCensorWordTimingJob(context.Background(), nil, AlignmentClaim{}); err == nil {
		t.Fatal("missing store was accepted")
	}
}

func TestCensorWordTimingKeyIsOneJobPerProject(t *testing.T) {
	if CensorWordTimingKey() != CensorWordTimingCaption || CensorWordTimingCaption != "censor-word-timing" {
		t.Fatalf("key = %s caption = %s", CensorWordTimingKey(), CensorWordTimingCaption)
	}
}
