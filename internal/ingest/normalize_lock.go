package ingest

import (
	"context"
	"log/slog"
	"os"
	"time"
)

// acquireNormalizeLock takes an exclusive lock for one faststart remux.
// held is true when this caller owns the lock. held is false when another
// owner released it and the caller should probe the file again.
// A lock is stale only when its heartbeat and the tmp file have both gone quiet.
func acquireNormalizeLock(ctx context.Context, lockPath, tmpPath string, stale, poll time.Duration) (bool, error) {
	announced := false
	sawOther := false
	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if _, err := os.Stat(lockPath); err == nil {
			if !normalizeLockStale(lockPath, tmpPath, stale) {
				sawOther = true
				if !announced {
					announced = true
					slog.Info("normalize already running; waiting for the in-progress remux", "lock", lockPath)
				}
				timer := time.NewTimer(poll)
				select {
				case <-ctx.Done():
					timer.Stop()
					return false, ctx.Err()
				case <-timer.C:
				}
				continue
			}
			_ = os.Remove(lockPath)
		}
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			if sawOther {
				// The in-progress remux released the lock. Probe again
				// instead of starting a second copy.
				_ = f.Close()
				_ = os.Remove(lockPath)
				return false, nil
			}
			_, _ = f.WriteString(time.Now().UTC().Format(time.RFC3339Nano))
			_ = f.Close()
			return true, nil
		}
		if os.IsExist(err) {
			sawOther = true
			continue
		}
		return false, err
	}
}

func normalizeLockStale(lockPath, tmpPath string, stale time.Duration) bool {
	lockInfo, err := os.Stat(lockPath)
	if err != nil {
		return true
	}
	if time.Since(lockInfo.ModTime()) < stale {
		return false
	}
	tmpInfo, err := os.Stat(tmpPath)
	if err != nil {
		return true
	}
	return time.Since(tmpInfo.ModTime()) >= stale
}

func heartbeatNormalizeLock(path string) func() {
	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				now := time.Now()
				_ = os.Chtimes(path, now, now)
			}
		}
	}()
	return func() { close(done) }
}
