package stitch

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"thirdcoast.systems/rewind/internal/db"
)

// AlignmentClaim is the immutable payload claimed by an alignment worker.
type AlignmentClaim struct {
	AlignmentJob
	OwnerID       string
	ProjectID     string
	Text          string
	SourceVideoID string
	SourceStartUS int64
	SourceEndUS   int64
	StartUS       int64
	EndUS         int64
}

// ClaimAlignment atomically claims one pending alignment job, or returns nil when empty.
func ClaimAlignment(ctx context.Context, dbc *db.DatabaseConnection, workerID string) (*AlignmentClaim, error) {
	var c AlignmentClaim
	var result []byte
	err := func() error {
		v, err := sqlcQueries(dbc).AlignmentWorkerClaimAlignmentArgs(ctx, workerID)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&c.ID, v.ID); err != nil {
			return err
		}
		if err = sqlcAssign(&c.CaptionID, v.CaptionID); err != nil {
			return err
		}
		if err = sqlcAssign(&c.Status, v.Status); err != nil {
			return err
		}
		if err = sqlcAssign(&c.Language, v.Language); err != nil {
			return err
		}
		if err = sqlcAssign(&c.ModelVersion, v.ModelVersion); err != nil {
			return err
		}
		if err = sqlcAssign(&c.AlignmentKey, v.AlignmentKey); err != nil {
			return err
		}
		if err = sqlcAssign(&c.OwnerID, v.JOwnerID); err != nil {
			return err
		}
		if err = sqlcAssign(&c.ProjectID, v.JProjectID); err != nil {
			return err
		}
		if err = sqlcAssign(&c.Text, v.Text); err != nil {
			return err
		}
		if err = sqlcAssign(&c.SourceVideoID, v.SourceVideoID); err != nil {
			return err
		}
		if err = sqlcAssign(&c.SourceStartUS, v.SourceStartUs); err != nil {
			return err
		}
		if err = sqlcAssign(&c.SourceEndUS, v.SourceEndUs); err != nil {
			return err
		}
		if err = sqlcAssign(&c.StartUS, v.StartUs); err != nil {
			return err
		}
		if err = sqlcAssign(&c.EndUS, v.EndUs); err != nil {
			return err
		}
		if err = sqlcAssign(&result, v.Result); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// touchAlignmentLease keeps a processing claim from being stolen while the
// aligner is still working. The claim returns to pending after ten minutes
// without an updated_at write, and nothing else writes during the job.
func touchAlignmentLease(ctx context.Context, dbc *db.DatabaseConnection, id interface{}, workerID string) func() {
	if dbc == nil || strings.TrimSpace(workerID) == "" {
		return func() {}
	}
	touchCtx := context.WithoutCancel(ctx)
	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				_, _ = dbc.Exec(touchCtx, `UPDATE stitch_alignment_jobs SET updated_at=now() WHERE id=$1 AND status='processing' AND locked_by=$2`, id, workerID)
			}
		}
	}()
	var once sync.Once
	return func() { once.Do(func() { close(done) }) }
}

// FinishAlignmentJob persists a worker result without changing the editor document.
func FinishAlignmentJob(ctx context.Context, dbc *db.DatabaseConnection, id interface{}, status string, result any, workerError string) error {
	b, e := json.Marshal(result)
	if e != nil {
		return e
	}
	e = sqlcQueries(dbc).AlignmentWorkerFinishAlignmentJobArgs(ctx, id, status, b, workerError)
	return e
}

// RunAlignmentWorker polls queued jobs until ctx is cancelled. Polling is the
// recovery path; database notifications may be added as a wake-up optimization.
func RunAlignmentWorker(ctx context.Context, dbc *db.DatabaseConnection, workerID string, poll time.Duration, run func(context.Context, *AlignmentClaim) (any, error), apply func(context.Context, *AlignmentClaim, any) error) error {
	if poll <= 0 {
		poll = 2 * time.Second
	}
	for {
		claim, err := ClaimAlignment(ctx, dbc, workerID)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		if claim != nil {
			result, runErr := run(ctx, claim)
			if runErr != nil {
				if err := FinishAlignmentJob(ctx, dbc, claim.ID, "error", map[string]any{"state": "error"}, runErr.Error()); err != nil {
					return err
				}
				continue
			}
			if err := apply(ctx, claim, result); err != nil {
				status := "error"
				if strings.Contains(err.Error(), "stale alignment result") {
					status = "stale"
				}
				if finishErr := FinishAlignmentJob(ctx, dbc, claim.ID, status, result, err.Error()); finishErr != nil {
					return finishErr
				}
				continue
			}
			continue
		}
		t := time.NewTimer(poll)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
}
