package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"thirdcoast.systems/rewind/internal/db"
)

func leaseCancellationFixture(t *testing.T) (context.Context, *pgxpool.Pool, *db.MlJob) {
	t.Helper()
	ctx, done := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(done)
	isolated := workerTestPool(t, ctx, 1)
	job := &db.MlJob{ID: uuidValue(t), VideoID: uuidValue(t), Kind: "audio_events", LeaseToken: uuidValue(t), FailureCount: 3, AttemptCapCount: 2}
	insertWorkerTestVideo(t, ctx, isolated, job.VideoID)
	if _, err := isolated.Exec(ctx, "INSERT INTO ml_jobs(id,video_id,kind,status,lease_token,locked_at,attempts,failure_count,attempt_cap_count) VALUES($1,$2,$3,'processing',$4,now(),1,$5,$6)", job.ID, job.VideoID, job.Kind, job.LeaseToken, job.FailureCount, job.AttemptCapCount); err != nil {
		t.Fatal(err)
	}
	return ctx, isolated, job
}

func TestHeartbeatStopsCancelledLeaseBeforeNextHeartbeat(t *testing.T) {
	ctx, pool, job := leaseCancellationFixture(t)
	q := db.New(pool)
	workCtx, stop := context.WithCancel(ctx)
	defer stop()
	go heartbeatML(workCtx, q, job, stop)
	if n, err := q.CancelMLJob(ctx, job.ID); err != nil || n != 1 {
		t.Fatalf("cancel rows=%d err=%v", n, err)
	}
	select {
	case <-workCtx.Done():
	case <-time.After(4 * time.Second):
		t.Fatal("cancelled lease did not stop its worker promptly")
	}
	if n, err := q.HeartbeatMLJob(ctx, &db.HeartbeatMLJobParams{ID: job.ID, LeaseToken: job.LeaseToken}); err != nil || n != 0 {
		t.Fatalf("stale heartbeat rows=%d err=%v", n, err)
	}
	if active, err := q.MLJobLeaseActive(ctx, job.ID, job.LeaseToken); err != nil || active {
		t.Fatalf("cancelled lease active=%v err=%v", active, err)
	}
}

func TestHeartbeatReadTimeoutDoesNotCancelOwnedLease(t *testing.T) {
	ctx, pool, job := leaseCancellationFixture(t)
	q := db.New(pool)
	held, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()
	workCtx, stop := context.WithCancel(ctx)
	defer stop()
	go heartbeatML(workCtx, q, job, stop)
	// Exhaust the single-connection pool beyond the two-second read timeout.
	// The unavailable read cannot prove that this lease was revoked.
	select {
	case <-workCtx.Done():
		t.Fatal("transient lease read timeout cancelled valid work")
	case <-time.After(3300 * time.Millisecond):
	}
	held.Release()
	if n, err := q.CancelMLJob(ctx, job.ID); err != nil || n != 1 {
		t.Fatalf("cancel after read recovery rows=%d err=%v", n, err)
	}
	select {
	case <-workCtx.Done():
	case <-time.After(4 * time.Second):
		t.Fatal("confirmed revoke did not cancel after database recovery")
	}
}

func TestShutdownFinishesOnlyOwnedLeaseAndRefundsClaim(t *testing.T) {
	for _, revoked := range []bool{false, true} {
		t.Run(map[bool]string{false: "owned", true: "revoked"}[revoked], func(t *testing.T) {
			ctx, pool, job := leaseCancellationFixture(t)
			q := db.New(pool)
			if revoked {
				if n, err := q.CancelMLJob(ctx, job.ID); err != nil || n != 1 {
					t.Fatalf("cancel rows=%d err=%v", n, err)
				}
			}
			shutdown, stop := context.WithCancel(ctx)
			stop()
			if err := finishMLJob(shutdown, q, job, context.Canceled); !errors.Is(err, context.Canceled) {
				t.Fatalf("finish error=%v", err)
			}
			row, err := q.GetMLJob(ctx, job.ID)
			if err != nil {
				t.Fatal(err)
			}
			if revoked {
				if row.Status != "cancelled" || row.AttemptCapCount != 2 {
					t.Fatalf("shutdown revived/refunded revoked claim: %+v", row)
				}
				if changed, err := q.FinishOwnedMLJob(ctx, &db.FinishMLJobParams{ID: job.ID, LeaseToken: job.LeaseToken, Status: "succeeded", ModelDigest: "", PromptVersion: ""}); err != nil || changed != 0 {
					t.Fatalf("revoked finish changed=%d err=%v", changed, err)
				}
			} else if row.Status != "queued" || row.AttemptCapCount != 1 || row.LockedAt.Valid || row.FailureCount != 3 {
				t.Fatalf("shutdown did not release/refund owned claim: %+v", row)
			}
		})
	}
}
