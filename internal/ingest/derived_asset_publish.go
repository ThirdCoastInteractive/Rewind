package ingest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
)

type stagedAssetReplacement struct {
	staged      string
	target      string
	prepared    string
	backup      string
	hadOriginal bool
	published   bool
}

func newDerivedAssetStage() (string, func(), error) {
	dir, err := os.MkdirTemp("", "rewind-derived-assets-*")
	if err != nil {
		return "", nil, fmt.Errorf("create derived asset staging directory: %w", err)
	}
	return dir, func() { _ = os.RemoveAll(dir) }, nil
}

func stagedAssetFiles(sourceRoot, targetRoot string) ([]string, []string, error) {
	var sources, targets []string
	err := filepath.WalkDir(sourceRoot, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to publish symlink asset %q", path)
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(sourceRoot, path)
		if err != nil {
			return err
		}
		sources = append(sources, path)
		targets = append(targets, filepath.Join(targetRoot, rel))
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	order := make([]int, len(sources))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(i, j int) bool { return targets[order[i]] < targets[order[j]] })
	sortedSources := make([]string, len(sources))
	sortedTargets := make([]string, len(targets))
	for i, index := range order {
		sortedSources[i], sortedTargets[i] = sources[index], targets[index]
	}
	return sortedSources, sortedTargets, nil
}

func publishStagedAssets(ctx context.Context, stagedPaths, targetPaths []string) error {
	if len(stagedPaths) == 0 || len(stagedPaths) != len(targetPaths) {
		return errors.New("invalid staged asset replacement set")
	}
	replacements := make([]stagedAssetReplacement, len(stagedPaths))
	cleanupPrepared := func() {
		for _, replacement := range replacements {
			if replacement.prepared != "" {
				_ = os.RemoveAll(filepath.Dir(replacement.prepared))
			}
		}
	}
	defer cleanupPrepared()

	for i := range stagedPaths {
		if err := ctx.Err(); err != nil {
			return err
		}
		replacement := stagedAssetReplacement{staged: stagedPaths[i], target: targetPaths[i]}
		parent := filepath.Dir(replacement.target)
		if err := os.MkdirAll(parent, 0755); err != nil {
			return fmt.Errorf("create asset destination directory: %w", err)
		}
		preparedDir, err := os.MkdirTemp(parent, ".rewind-derived-publish-*")
		if err != nil {
			return fmt.Errorf("create asset publish staging directory: %w", err)
		}
		replacement.prepared = filepath.Join(preparedDir, "payload")
		// Track the staging directory before copying so a failed or cancelled
		// copy is still cleaned up by cleanupPrepared.
		replacements[i] = replacement
		if err := copyAssetPath(ctx, replacement.staged, replacement.prepared); err != nil {
			return fmt.Errorf("prepare derived asset replacement: %w", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	rollback := func() error {
		var rollbackErr error
		for i := len(replacements) - 1; i >= 0; i-- {
			replacement := &replacements[i]
			if replacement.published {
				if err := os.RemoveAll(replacement.target); err != nil && rollbackErr == nil {
					rollbackErr = err
				}
			}
			if replacement.hadOriginal {
				if err := os.Rename(replacement.backup, replacement.target); err != nil && rollbackErr == nil {
					rollbackErr = err
				}
			}
		}
		return rollbackErr
	}

	for i := range replacements {
		replacement := &replacements[i]
		if err := ctx.Err(); err != nil {
			if rollbackErr := rollback(); rollbackErr != nil {
				return fmt.Errorf("publish cancelled: %w (restore prior assets: %v)", err, rollbackErr)
			}
			return err
		}
		if info, err := os.Lstat(replacement.target); err == nil {
			if !info.Mode().IsRegular() {
				failure := fmt.Errorf("refusing to replace non-regular derived asset target %q", replacement.target)
				if rollbackErr := rollback(); rollbackErr != nil {
					return fmt.Errorf("%w (restore prior assets: %v)", failure, rollbackErr)
				}
				return failure
			}
			backupFile, createErr := os.CreateTemp(filepath.Dir(replacement.target), ".rewind-derived-backup-*")
			if createErr != nil {
				if rollbackErr := rollback(); rollbackErr != nil {
					return fmt.Errorf("create prior asset backup: %w (restore prior assets: %v)", createErr, rollbackErr)
				}
				return fmt.Errorf("create prior asset backup: %w", createErr)
			}
			replacement.backup = backupFile.Name()
			if err := backupFile.Close(); err != nil {
				_ = os.Remove(replacement.backup)
				if rollbackErr := rollback(); rollbackErr != nil {
					return fmt.Errorf("prepare prior asset backup: %w (restore prior assets: %v)", err, rollbackErr)
				}
				return fmt.Errorf("prepare prior asset backup: %w", err)
			}
			if err := os.Remove(replacement.backup); err != nil {
				if rollbackErr := rollback(); rollbackErr != nil {
					return fmt.Errorf("prepare prior asset backup: %w (restore prior assets: %v)", err, rollbackErr)
				}
				return fmt.Errorf("prepare prior asset backup: %w", err)
			}
			if err := os.Rename(replacement.target, replacement.backup); err != nil {
				if rollbackErr := rollback(); rollbackErr != nil {
					return fmt.Errorf("preserve prior asset: %w (restore prior assets: %v)", err, rollbackErr)
				}
				return fmt.Errorf("preserve prior asset: %w", err)
			}
			replacement.hadOriginal = true
		} else if !errors.Is(err, fs.ErrNotExist) {
			if rollbackErr := rollback(); rollbackErr != nil {
				return fmt.Errorf("inspect prior asset: %w (restore prior assets: %v)", err, rollbackErr)
			}
			return fmt.Errorf("inspect prior asset: %w", err)
		}
		if err := os.Rename(replacement.prepared, replacement.target); err != nil {
			if rollbackErr := rollback(); rollbackErr != nil {
				return fmt.Errorf("publish derived asset: %w (restore prior assets: %v)", err, rollbackErr)
			}
			return fmt.Errorf("publish derived asset: %w", err)
		}
		replacement.published = true
	}
	for _, replacement := range replacements {
		if replacement.hadOriginal {
			_ = os.RemoveAll(replacement.backup)
		}
	}
	return nil
}

func copyAssetPath(ctx context.Context, source, destination string) error {
	info, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("refusing to publish non-regular derived asset %q", source)
	}
	return copyAssetFile(ctx, source, destination, info.Mode())
}

func copyAssetFile(ctx context.Context, source, destination string, mode os.FileMode) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode.Perm())
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(output, &contextReader{ctx: ctx, reader: input})
	closeErr := output.Close()
	if copyErr != nil {
		_ = os.Remove(destination)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(destination)
		return closeErr
	}
	return nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}
