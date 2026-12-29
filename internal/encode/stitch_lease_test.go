package encode

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestClassifyStitchLease(t *testing.T) {
	owner := "encoder-a"
	cases := []struct {
		name      string
		status    string
		lockedBy  string
		finishing bool
		want      stitchLeaseFate
	}{
		{"still ours", string(db.ExportStatusProcessing), owner, false, stitchLeaseOwned},
		{"other worker claimed the reset row", string(db.ExportStatusProcessing), "encoder-b", false, stitchLeaseLost},
		{"reset put it back on the queue", string(db.ExportStatusQueued), "", false, stitchLeaseLost},
		{"someone else already finished", string(db.ExportStatusReady), "", false, stitchLeaseLost},
		{"we are writing ready", string(db.ExportStatusReady), "", true, stitchLeaseSettled},
		{"cancelled while we own it", string(db.ExportStatusCancelled), owner, false, stitchLeaseCancelled},
		{"cancelled after the lock was cleared", string(db.ExportStatusCancelled), "", false, stitchLeaseCancelled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyStitchLease(tc.status, tc.lockedBy, owner, tc.finishing)
			if got != tc.want {
				t.Fatalf("classify(%s, %s) = %d, want %d", tc.status, tc.lockedBy, got, tc.want)
			}
		})
	}
	if got := classifyStitchLease(string(db.ExportStatusQueued), "", "", false); got != stitchLeaseOwned {
		t.Fatalf("empty owner changed fate to %d", got)
	}
}

func TestLostClaimDoesNotLookLikeCancel(t *testing.T) {
	st := &stitchClaimState{owner: "encoder-a", lost: true}
	ctx := context.WithValue(context.Background(), stitchClaimStateKey{}, st)
	err := lostStitchClaimResult(ctx, nil, pgtype.UUID{})
	if !errors.Is(err, errStitchLostClaim) {
		t.Fatalf("err = %v", err)
	}
	if errors.Is(err, errStitchCancelled) {
		t.Fatal("lost claim was treated as a cancel")
	}
}
