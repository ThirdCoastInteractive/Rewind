package main

import (
	"context"
	"log/slog"
	"time"

	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runner"
)

// yieldForOpenCard unloads the context model when an open caption span, or a
// speaker model, is waiting for the card. The caller returns errGPUPeerYield
// and does not start another context batch.
func yieldForOpenCard(ctx context.Context, q *db.Queries, ollama *mlcore.Ollama) (bool, error) {
	if q == nil {
		return false, nil
	}
	needed, err := q.OpenCardNeeded(ctx)
	if err != nil || !needed {
		return false, err
	}
	if ollama != nil {
		if uerr := ollama.Unload(ctx); uerr != nil {
			slog.Warn("unload context model", "error", uerr)
		}
	}
	if !waitForFreeMB(ctx, runner.WhisperMB) {
		return true, nil
	}
	if err := q.ReleaseOpenCardWaits(ctx); err != nil {
		return false, err
	}
	return true, nil
}

// releaseCardWhenFree lets a parked caption or speaker job claim again once
// the card has room. The context model is not loaded from this path.
func releaseCardWhenFree(ctx context.Context, q *db.Queries) {
	if q == nil {
		return
	}
	free, ok := freeVRAMMB(ctx)
	if !ok || free < runner.WhisperMB {
		return
	}
	if err := q.ReleaseOpenCardWaits(ctx); err != nil {
		slog.Warn("release card waits", "error", err)
	}
}

func waitForFreeMB(ctx context.Context, minMB int) bool {
	deadline := time.Now().Add(20 * time.Second)
	for {
		if free, ok := freeVRAMMB(ctx); ok && free >= minMB {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
	}
}
