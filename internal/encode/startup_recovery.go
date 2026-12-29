package encode

import (
	"context"
	"log/slog"
)

type startupRecoveryQueries interface {
	ResetStuckExports(context.Context) error
	ResetStuckStitchJobs(context.Context) error
}

// Startup uses the same heartbeat-based recovery as the periodic worker: another
// encoder may still own a processing job when this process starts.
func recoverStartupExports(ctx context.Context, q startupRecoveryQueries, skip bool) {
	if skip {
		slog.Info("Skipping startup export recovery for auxiliary encoder")
		return
	}
	slog.Info("Recovering stuck exports from previous service instances")
	if err := q.ResetStuckExports(ctx); err != nil {
		slog.Error("failed to recover stuck exports", "error", err)
	}
	if err := q.ResetStuckStitchJobs(ctx); err != nil {
		slog.Error("failed to recover processing stitch jobs", "error", err)
	}
}
