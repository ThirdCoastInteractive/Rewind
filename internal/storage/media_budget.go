package storage

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"thirdcoast.systems/rewind/pkg/plugin"
)

// MediaBudget reports Rewind media files, not the whole volume (which can
// contain other applications). The database, backups and ML models live outside
// these mounts. An omitted or zero limit preserves existing installations.
type MediaBudget struct {
	Limit     uint64 `json:"limit_bytes"`
	Used      uint64 `json:"used_bytes"`
	Reserved  uint64 `json:"reserved_bytes"`
	Remaining uint64 `json:"remaining_bytes"`
}

func mediaLimit() (uint64, error) {
	if plugin.LiveIngest() != nil {
		return 0, nil
	}
	s := strings.TrimSpace(os.Getenv("REWIND_STORAGE_TARGET_GB"))
	if s == "" {
		return 0, nil
	}
	gb, err := strconv.ParseUint(s, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("%w: invalid media storage limit. Set a whole number in the launcher", ErrDiskLow)
	}
	return gb << 30, nil
}

type mediaMeter struct {
	sync.Mutex
	key            string
	used, reserved uint64
	measured       time.Time
}

// Only the self-hosted web process admits uploads, downloads and exports.
// Share measurements across concurrent workers. Count incoming bytes before
// opening the destination so simultaneous uploads cannot spend the same space.
var meter mediaMeter

func mediaRoots() []string {
	roots := []string{}
	for _, p := range []string{MediaRoot(), os.Getenv("SPOOL_DIR"), os.Getenv("EXPORTS_DIR")} {
		if p == "" {
			continue
		}
		root := filepath.Clean(p)
		nested := false
		for _, base := range roots {
			if withinBudgetRoot(base, root) {
				nested = true
				break
			}
		}
		if nested {
			continue
		}
		kept := roots[:0]
		for _, base := range roots {
			if !withinBudgetRoot(root, base) {
				kept = append(kept, base)
			}
		}
		roots = append(kept, root)
	}
	return roots
}

func withinBudgetRoot(base, path string) bool {
	rel, err := filepath.Rel(base, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func measureMedia(ctx context.Context, roots []string) (uint64, error) {
	var used uint64
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// Capture and export workers may move a temporary file during this scan.
			if path != root && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			if path == root && !entry.IsDir() {
				return errors.New("media root must be a directory")
			}
			if !entry.Type().IsRegular() {
				return nil
			} // Do not follow symlinks.
			info, err := entry.Info()
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			used += uint64(info.Size())
			return nil
		})
		if err != nil {
			return 0, err
		}
	}
	return used, nil
}

func (m *mediaMeter) snapshot(ctx context.Context, limit uint64, refresh bool) (MediaBudget, error) {
	b := MediaBudget{Limit: limit}
	if limit == 0 {
		return b, nil
	}
	roots := mediaRoots()
	key := strings.Join(roots, "\x00")
	if refresh || m.key != key || time.Since(m.measured) >= 3*time.Second {
		used, err := measureMedia(ctx, roots)
		if err != nil {
			if ctx.Err() != nil {
				return b, ctx.Err()
			}
			return b, fmt.Errorf("%w: cannot measure media storage. Reconnect the recording drive and check folder permissions: %w", ErrDiskLow, err)
		}
		m.used, m.measured, m.key = used, time.Now(), key
	}
	b.Used, b.Reserved = m.used, m.reserved
	if b.Used < limit && b.Reserved < limit-b.Used {
		b.Remaining = limit - b.Used - b.Reserved
	}
	return b, nil
}

func InspectMediaBudget(ctx context.Context) (MediaBudget, error) {
	limit, err := mediaLimit()
	if err != nil || limit == 0 {
		return MediaBudget{}, err
	}
	meter.Lock()
	defer meter.Unlock()
	return meter.snapshot(ctx, limit, true)
}

func (b MediaBudget) check(size uint64) error {
	if b.Limit != 0 && (b.Remaining == 0 || size > b.Remaining) {
		return fmt.Errorf("%w: media limit %s, %s remaining. Increase the media limit in Start Rewind or free space, then retry. Existing recordings were kept", ErrDiskLow, humanBytes(b.Limit), humanBytes(b.Remaining))
	}
	return nil
}

// ReserveMedia charges a known-length upload or chunk before the first write.
// The release callback reconciles the exact bytes written, including short reads.
func ReserveMedia(ctx context.Context, size uint64) (func(uint64), error) {
	limit, err := mediaLimit()
	if err != nil {
		return nil, err
	}
	if limit == 0 {
		return func(uint64) {}, nil
	}
	meter.Lock()
	defer meter.Unlock()
	b, err := meter.snapshot(ctx, limit, false)
	if err != nil {
		return nil, err
	}
	if err = b.check(size); err != nil {
		return nil, err
	}
	meter.reserved += size
	measured := meter.measured
	var once sync.Once
	return func(written uint64) {
		once.Do(func() {
			meter.Lock()
			defer meter.Unlock()
			meter.reserved -= size
			if meter.measured == measured {
				meter.used += written
			} else if written != 0 {
				// A concurrent scan may already include some or all of this
				// upload. Reconcile from disk at the next admission check.
				meter.measured = time.Time{}
			}
		})
	}, nil
}

// RunMediaWriter monitors external encoders and live downloads whose final
// length cannot be known in advance. The worker keeps its normal recovery path.
// Never remove an existing file, shrink the archive or mark a partial job ready.
func RunMediaWriter(ctx context.Context, write func(context.Context) error) error {
	b, err := InspectMediaBudget(ctx)
	if err != nil {
		return err
	}
	if b.Limit == 0 {
		return write(ctx)
	}
	if err = b.check(0); err != nil {
		return err
	}
	run, cancel := context.WithCancelCause(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		timer := time.NewTicker(3 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-run.Done():
				return
			case <-timer.C:
				meter.Lock()
				current, e := meter.snapshot(run, b.Limit, false)
				meter.Unlock()
				if e == nil {
					e = current.check(0)
				}
				if e != nil {
					cancel(e)
					return
				}
			}
		}
	}()
	defer cancel(nil)
	err = write(run)
	cancel(nil)
	<-done
	if cause := context.Cause(run); errors.Is(cause, ErrDiskLow) {
		return cause
	}
	return err
}
