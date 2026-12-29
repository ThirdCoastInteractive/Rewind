package encode

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// stitchLeaseTouch is how often a live owner refreshes updated_at.
// ResetStuckStitchJobs requeues a processing row after 30 minutes without a
// touch. Copy-concat can spend longer than that inside one ffmpeg without the
// percent changing, so the touch cannot depend on progress ticks.
const stitchLeaseTouch = 15 * time.Second

// errStitchLostClaim means this worker no longer owns the row. The replacement
// claim, or a ready file another worker already wrote, must be left alone.
var errStitchLostClaim = errors.New("stitch claim lost")

type stitchLeaseFate int

const (
	stitchLeaseOwned stitchLeaseFate = iota
	stitchLeaseLost
	stitchLeaseCancelled
	stitchLeaseSettled
)

// classifyStitchLease decides whether this worker may still write the job.
// queued and a different locked_by are the ResetStuck steal. ready/error
// while this worker is not itself finishing means someone else completed it.
func classifyStitchLease(status, lockedBy, owner string, finishing bool) stitchLeaseFate {
	if status == string(db.ExportStatusCancelled) {
		return stitchLeaseCancelled
	}
	if owner == "" {
		return stitchLeaseOwned
	}
	switch status {
	case string(db.ExportStatusProcessing):
		if lockedBy == owner {
			return stitchLeaseOwned
		}
		return stitchLeaseLost
	case string(db.ExportStatusQueued):
		return stitchLeaseLost
	default:
		if finishing {
			return stitchLeaseSettled
		}
		return stitchLeaseLost
	}
}

type stitchClaimStateKey struct{}

// stitchClaimState is shared by the lease watcher and the encode goroutine.
type stitchClaimState struct {
	mu        sync.Mutex
	owner     string
	lost      bool
	finishing bool
	lastTouch time.Time
}

func (s *stitchClaimState) markLost() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.lost = true
	s.mu.Unlock()
}

func (s *stitchClaimState) isLost() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lost
}

func (s *stitchClaimState) markFinishing() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.finishing = true
	s.mu.Unlock()
}

func (s *stitchClaimState) isFinishing() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.finishing
}

func (s *stitchClaimState) touchDue(now time.Time) bool {
	if s == nil || s.owner == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastTouch.IsZero() || now.Sub(s.lastTouch) >= stitchLeaseTouch
}

func (s *stitchClaimState) markTouched(now time.Time) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.lastTouch = now
	s.mu.Unlock()
}

func stitchClaimStateFrom(ctx context.Context) *stitchClaimState {
	if ctx == nil {
		return nil
	}
	st, _ := ctx.Value(stitchClaimStateKey{}).(*stitchClaimState)
	return st
}

func stitchOwner(ctx context.Context) string {
	st := stitchClaimStateFrom(ctx)
	if st == nil {
		return ""
	}
	return st.owner
}

func inspectStitchLease(ctx context.Context, q *db.Queries, id pgtype.UUID, st *stitchClaimState) stitchLeaseFate {
	owner := ""
	finishing := false
	if st != nil {
		owner = st.owner
		finishing = st.isFinishing()
	}
	if q == nil || !id.Valid || owner == "" {
		if stitchJobCancelled(ctx, q, id) {
			return stitchLeaseCancelled
		}
		return stitchLeaseOwned
	}
	snap, err := q.StitchLeaseSnapshot(context.WithoutCancel(ctx), id)
	if err != nil {
		return stitchLeaseOwned
	}
	return classifyStitchLease(snap.Status, snap.LockedBy, owner, finishing)
}

// lostStitchClaimResult reports a stolen claim. It does not delete the output.
func lostStitchClaimResult(ctx context.Context, q *db.Queries, id pgtype.UUID) error {
	st := stitchClaimStateFrom(ctx)
	if st == nil || st.owner == "" {
		return nil
	}
	if st.isLost() {
		return errStitchLostClaim
	}
	if inspectStitchLease(ctx, q, id, st) == stitchLeaseLost {
		st.markLost()
		return errStitchLostClaim
	}
	return nil
}

func touchStitchLease(ctx context.Context, q *db.Queries, id pgtype.UUID, st *stitchClaimState) stitchLeaseFate {
	if st == nil || q == nil || st.owner == "" || !st.touchDue(time.Now()) {
		return stitchLeaseOwned
	}
	ok, err := q.TouchStitchLease(context.WithoutCancel(ctx), id, st.owner)
	if err != nil {
		slog.Warn("stitch lease touch failed", "job_id", uuidString(id), "error", err)
		return stitchLeaseOwned
	}
	if ok {
		st.markTouched(time.Now())
		return stitchLeaseOwned
	}
	return inspectStitchLease(ctx, q, id, st)
}

// setStitchPIDOwned records pid only while this worker owns the claim.
func setStitchPIDOwned(ctx context.Context, q *db.Queries, id pgtype.UUID, pid *int32) {
	owner := stitchOwner(ctx)
	if owner == "" {
		if q == nil {
			return
		}
		_ = q.UpdateStitchJobPID(ctx, &db.UpdateStitchJobPIDParams{ID: id, Pid: pid})
		return
	}
	ok, err := q.SetStitchJobPIDOwned(ctx, id, owner, pid)
	if err != nil {
		slog.Warn("could not record stitch pid", "job_id", uuidString(id), "error", err)
		return
	}
	if !ok {
		if st := stitchClaimStateFrom(ctx); st != nil {
			st.markLost()
		}
	}
}
