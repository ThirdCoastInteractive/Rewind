// Package scratch reaps abandoned renderer and segment proof workspaces.
package scratch

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"regexp"
	"time"
)

var (
	renderDir  = regexp.MustCompile(`^\.stitch-parts-[0-9]+$`)
	renderFile = regexp.MustCompile(`^(part-[0-9]+\.nut|timeline\.ffconcat)$`)
	userDir    = regexp.MustCompile(`^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$`)
	cacheDir   = regexp.MustCompile(`^[a-f0-9]{64}$`)
	proofDir   = regexp.MustCompile(`^tmp[a-z0-9_]{8}$`)
	proofFile  = regexp.MustCompile(`^canonical\.sqlite$`)
)

const retention = 24 * time.Hour

// KeepAlive protects earlier parts during long encodes, including the final mux.
func KeepAlive(dir string) func() {
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		tick := time.NewTicker(5 * time.Minute)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case now := <-tick.C:
				if err := os.Chtimes(dir, now, now); err != nil {
					slog.Warn("refresh render scratch timestamp", "error", err)
				}
			}
		}
	}()
	return func() { close(done); <-stopped }
}

func RunRenders(ctx context.Context, exports string) {
	run(ctx, exports, "stitch", []*regexp.Regexp{renderDir}, renderFile)
}

func RunProofs(ctx context.Context, spool string) {
	run(ctx, spool, "segments", []*regexp.Regexp{userDir, cacheDir, proofDir}, proofFile)
}

func run(ctx context.Context, base, sub string, layout []*regexp.Regexp, allowed *regexp.Regexp) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for ctx.Err() == nil {
		bytes, err := sweep(ctx, base, sub, layout, allowed, time.Now().Add(-retention))
		if err != nil && ctx.Err() == nil {
			slog.Warn("scratch cleanup incomplete", "area", sub, "error", err)
		}
		if bytes > 0 {
			slog.Info("removed stale scratch files", "area", sub, "bytes", bytes)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func sweep(ctx context.Context, base, sub string, layout []*regexp.Regexp, allowed *regexp.Regexp, cutoff time.Time) (int64, error) {
	root, err := os.OpenRoot(base)
	if err != nil {
		return 0, err
	}
	defer root.Close()
	info, err := root.Lstat(sub)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil || !info.IsDir() {
		return 0, err
	}
	return visit(ctx, root, sub, layout, allowed, cutoff)
}

// Open only known directory levels. Never walk the segment blobs or follow
// links. An unexpected entry or any recent write protects the entire leaf.
func visit(ctx context.Context, parent *os.Root, name string, layout []*regexp.Regexp, allowed *regexp.Regexp, cutoff time.Time) (int64, error) {
	dir, err := parent.OpenRoot(name)
	if err != nil {
		return 0, err
	}
	defer dir.Close()
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return 0, err
	}
	var bytes int64
	if len(layout) > 0 {
		var first error
		for _, e := range entries {
			if ctx.Err() != nil {
				return bytes, ctx.Err()
			}
			if !e.IsDir() || !layout[0].MatchString(e.Name()) {
				continue
			}
			n, err := visit(ctx, dir, e.Name(), layout[1:], allowed, cutoff)
			bytes += n
			if err != nil && first == nil && !errors.Is(err, os.ErrNotExist) {
				first = err
			}
		}
		return bytes, first
	}
	for _, e := range entries {
		if !allowed.MatchString(e.Name()) {
			return 0, nil
		}
		info, err := dir.Lstat(e.Name())
		if err != nil {
			return 0, err
		}
		if !info.Mode().IsRegular() || !info.ModTime().Before(cutoff) {
			return 0, nil
		}
	}
	info, err := dir.Stat(".")
	if err != nil || !info.ModTime().Before(cutoff) {
		return 0, err
	}
	for _, e := range entries {
		if ctx.Err() != nil {
			return bytes, ctx.Err()
		}
		info, err := dir.Lstat(e.Name())
		if err != nil {
			return bytes, err
		}
		if !info.Mode().IsRegular() || !info.ModTime().Before(cutoff) {
			return bytes, nil
		}
		if err := dir.Remove(e.Name()); err != nil {
			return bytes, err
		}
		bytes += info.Size()
	}
	// A concurrent writer prevents removal of a nonempty directory.
	dir.Close()
	return bytes, parent.Remove(name)
}
