package storage

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/google/uuid"
)

type cleanupFileStamp struct {
	Path       string `json:"path"`
	Size       int64  `json:"size"`
	ModifiedNS int64  `json:"modified_ns"`
}

func stampCleanupSnapshot(root string, item uuid.UUID, manifest []string) ([]cleanupFileStamp, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	base := filepath.Join(root, ".rewind-cleanup-snapshots", item.String())
	resolved, err := filepath.EvalSymlinks(base)
	if err != nil || resolved != base {
		return nil, errors.New("cleanup snapshot directory is invalid")
	}
	stamps := make([]cleanupFileStamp, 0, len(manifest))
	for _, name := range manifest {
		clean := filepath.Clean(name)
		if filepath.IsAbs(clean) || clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) {
			return nil, fmt.Errorf("invalid cleanup file path %q", name)
		}
		info, err := os.Lstat(filepath.Join(base, clean))
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("cleanup snapshot missing: %s", name)
		}
		stamps = append(stamps, cleanupFileStamp{Path: clean, Size: info.Size(), ModifiedNS: info.ModTime().UnixNano()})
	}
	return stamps, nil
}

func verifyCleanupStamps(root, quarantine string, item uuid.UUID, stamps []cleanupFileStamp) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	paths := make([]string, 0, len(stamps))
	for _, stamp := range stamps {
		paths = append(paths, stamp.Path)
	}
	if err := verifyCleanupSnapshot(root, quarantine, item, paths); err != nil {
		return err
	}
	base := filepath.Join(root, ".rewind-cleanup-snapshots", item.String())
	for _, stamp := range stamps {
		info, err := os.Lstat(filepath.Join(base, stamp.Path))
		if err != nil || info.Size() != stamp.Size || info.ModTime().UnixNano() != stamp.ModifiedNS {
			return fmt.Errorf("cleanup file contents changed: %s", stamp.Path)
		}
	}
	return nil
}

// verifyCleanupSource checks the planned files before moving the source
// directory. Unlike recovery, preparation cannot accept missing files.
func verifyCleanupSource(root string, video, item uuid.UUID, stamps []cleanupFileStamp) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	base := filepath.Join(root, ".rewind-cleanup-snapshots", item.String())
	source := filepath.Join(root, video.String())
	for _, dir := range []string{source, base} {
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("cleanup source or snapshot is missing")
		}
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil || resolved != dir {
			return errors.New("cleanup source traverses a symlink")
		}
	}
	for _, stamp := range stamps {
		clean := filepath.Clean(stamp.Path)
		if filepath.IsAbs(clean) || clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) {
			return fmt.Errorf("invalid cleanup snapshot path %q", stamp.Path)
		}
		original, err := os.Lstat(filepath.Join(source, clean))
		if err != nil || !original.Mode().IsRegular() {
			return fmt.Errorf("cleanup source is missing or changed: %s", stamp.Path)
		}
		pinned, err := os.Lstat(filepath.Join(base, clean))
		if err != nil || !pinned.Mode().IsRegular() || !os.SameFile(original, pinned) || pinned.Size() != stamp.Size || pinned.ModTime().UnixNano() != stamp.ModifiedNS {
			return fmt.Errorf("cleanup source changed: %s", stamp.Path)
		}
	}
	return nil
}

// markCleanupDirectory records which particular source directory was prepared
// for an item. It never follows a marker symlink or overwrites an existing file.
func markCleanupDirectory(root string, video, item uuid.UUID) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil || realRoot != root {
		return errors.New("cleanup root must be an existing directory without symlinks")
	}
	dir := filepath.Join(root, video.String())
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("cleanup source is not a directory")
	}
	marker := filepath.Join(dir, ".rewind-cleanup-"+item.String())
	file, err := os.OpenFile(marker, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, fs.ErrExist) {
		info, statErr := os.Lstat(marker)
		if statErr != nil || !info.Mode().IsRegular() {
			return errors.New("cleanup marker is invalid")
		}
		data, readErr := os.ReadFile(marker)
		if readErr != nil || string(data) != item.String() {
			return errors.New("cleanup marker does not match item")
		}
		return nil
	}
	if err != nil {
		return err
	}
	_, writeErr := file.WriteString(item.String())
	if writeErr == nil {
		writeErr = file.Sync()
	}
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

// snapshotCleanupFiles pins the exact file identities using hard links in a
// private, per-item directory. This is cheap even for large video files, and a
// replaced source path no longer compares equal to its saved identity.
func snapshotCleanupFiles(root string, video, item uuid.UUID, manifest []string) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil || resolved != root {
		return errors.New("cleanup root must be an existing directory without symlinks")
	}
	source := filepath.Join(root, video.String())
	base := filepath.Join(root, ".rewind-cleanup-snapshots")
	if err := os.Mkdir(base, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	info, err := os.Lstat(base)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("invalid cleanup snapshot directory")
	}
	snapshot := filepath.Join(base, item.String())
	if err := os.Mkdir(snapshot, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	info, err = os.Lstat(snapshot)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("invalid cleanup item snapshot")
	}
	for _, name := range manifest {
		clean := filepath.Clean(name)
		if filepath.IsAbs(clean) || clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) {
			return fmt.Errorf("invalid cleanup snapshot path %q", name)
		}
		from := filepath.Join(source, clean)
		fileInfo, err := os.Lstat(from)
		if err != nil {
			return err
		}
		if !fileInfo.Mode().IsRegular() {
			return fmt.Errorf("snapshot source is not a regular file: %s", name)
		}
		parent, err := filepath.EvalSymlinks(filepath.Dir(from))
		if err != nil || !withinOrEqual(source, parent) {
			return fmt.Errorf("snapshot source traverses a symlink: %s", name)
		}
		to := filepath.Join(snapshot, clean)
		if err := os.MkdirAll(filepath.Dir(to), 0700); err != nil {
			return err
		}
		parent, err = filepath.EvalSymlinks(filepath.Dir(to))
		if err != nil || !withinOrEqual(snapshot, parent) {
			return fmt.Errorf("snapshot destination traverses a symlink: %s", name)
		}
		if err := os.Link(from, to); err != nil && !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("pin cleanup file %s: %w", name, err)
		}
		pinned, err := os.Lstat(to)
		if err != nil || !pinned.Mode().IsRegular() || !os.SameFile(fileInfo, pinned) {
			return fmt.Errorf("cleanup file changed while pinning: %s", name)
		}
	}
	return nil
}

// verifyCleanupSnapshot refuses to remove files if any path was replaced or
// disappeared since its identity was pinned.
func verifyCleanupSnapshot(root, quarantine string, item uuid.UUID, manifest []string) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil || realRoot != root {
		return errors.New("cleanup root must be an existing directory without symlinks")
	}
	if quarantine != filepath.Join(root, ".rewind-cleanup", item.String()) {
		return errors.New("invalid quarantine path")
	}
	snapshot := filepath.Join(root, ".rewind-cleanup-snapshots", item.String())
	for _, dir := range []string{quarantine, snapshot} {
		info, statErr := os.Lstat(dir)
		resolved, resolveErr := filepath.EvalSymlinks(dir)
		if statErr != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || resolveErr != nil || resolved != dir {
			return errors.New("cleanup directory is missing or traverses a symlink")
		}
	}
	for _, name := range manifest {
		clean := filepath.Clean(name)
		if filepath.IsAbs(clean) || clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) {
			return fmt.Errorf("invalid cleanup snapshot path %q", name)
		}
		pinned, err := os.Lstat(filepath.Join(snapshot, clean))
		if err != nil || !pinned.Mode().IsRegular() {
			return fmt.Errorf("cleanup snapshot is missing or changed: %s", name)
		}
		original, err := os.Lstat(filepath.Join(quarantine, clean))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || !original.Mode().IsRegular() || !os.SameFile(original, pinned) {
			return fmt.Errorf("quarantined file identity changed: %s", name)
		}
	}
	return nil
}

// cleanupDirectory moves only a directory marked for this exact cleanup item.
// A restarted worker reuses the quarantined directory and never touches a new
// directory subsequently created at the video's original path.
func cleanupDirectory(root string, video, item uuid.UUID) (string, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil || realRoot != root {
		return "", errors.New("cleanup root must be an existing directory without symlinks")
	}
	base := filepath.Join(root, ".rewind-cleanup")
	if err := os.Mkdir(base, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	info, err := os.Lstat(base)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("invalid cleanup directory")
	}
	source := filepath.Join(root, video.String())
	destination := filepath.Join(base, item.String())
	marker := ".rewind-cleanup-" + item.String()
	verify := func(dir string) error {
		info, err := os.Lstat(dir)
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("cleanup target is not a directory")
		}
		markerPath := filepath.Join(dir, marker)
		info, err = os.Lstat(markerPath)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("cleanup marker is not a regular file")
		}
		content, err := os.ReadFile(markerPath)
		if err != nil {
			return err
		}
		if string(content) != item.String() {
			return errors.New("cleanup marker does not match item")
		}
		return nil
	}
	if _, err := os.Lstat(destination); err == nil {
		if err := verify(destination); err != nil {
			return "", fmt.Errorf("invalid existing quarantine: %w", err)
		}
		return destination, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if err := verify(source); err != nil {
		return "", fmt.Errorf("cleanup source is not marked: %w", err)
	}
	if err := os.Rename(source, destination); err != nil {
		return "", err
	}
	if err := verify(destination); err != nil {
		return "", fmt.Errorf("quarantine moved but could not be verified: %w", err)
	}
	return destination, nil
}

// removeQuarantined removes only the supplied manifest. Unexpected files or
// symlinks stop the attempt; already-removed files are safe to skip on retry.
func removeQuarantined(root string, item uuid.UUID, manifest []string) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil || realRoot != root {
		return errors.New("cleanup root must be an existing directory without symlinks")
	}
	dir := filepath.Join(root, ".rewind-cleanup", item.String())
	marker := ".rewind-cleanup-" + item.String()
	markerPath := filepath.Join(dir, marker)
	info, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("invalid quarantined directory")
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || resolved != dir {
		return errors.New("quarantine directory traverses a symlink")
	}
	markerInfo, err := os.Lstat(markerPath)
	if err != nil || !markerInfo.Mode().IsRegular() {
		return errors.New("quarantine marker is missing or invalid")
	}
	content, err := os.ReadFile(markerPath)
	if err != nil || string(content) != item.String() {
		return errors.New("quarantine marker does not match item")
	}
	allowed := make(map[string]bool, len(manifest))
	for _, name := range manifest {
		clean := filepath.Clean(name)
		if filepath.IsAbs(clean) || clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) || clean == marker {
			return fmt.Errorf("invalid cleanup manifest path %q", name)
		}
		allowed[clean] = true
	}
	var files, dirs []string
	err = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == dir {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink in quarantine: %s", rel)
		}
		if entry.IsDir() {
			dirs = append(dirs, path)
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("non-regular file in quarantine: %s", rel)
		}
		if rel == marker {
			return nil
		}
		if !allowed[rel] {
			return fmt.Errorf("unexpected file in quarantine: %s", rel)
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		return err
	}
	for _, path := range files {
		if err := safeRemove(root, path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, path := range dirs {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	// Keep the marker until the worker has durably recorded completion. This
	// makes a crash before that record an ordinary retry.
	return nil
}

// parkUnlistedFiles moves files that this confirm did not choose out of the
// quarantined directory. removeQuarantined then deletes only the manifest.
// A retry continues the move. The parked copies go back after the database
// commit, including when that commit already happened and the process restarted.
func parkUnlistedFiles(root string, item uuid.UUID, manifest []string) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil || realRoot != root {
		return errors.New("cleanup root must be an existing directory without symlinks")
	}
	dir := filepath.Join(root, ".rewind-cleanup", item.String())
	info, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("invalid quarantined directory")
	}
	allowed, err := manifestSet(manifest)
	if err != nil {
		return err
	}
	marker := ".rewind-cleanup-" + item.String()
	keep := filepath.Join(root, ".rewind-cleanup-keep", item.String())
	var moving []string
	err = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == dir || entry.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(dir, path)
		if relErr != nil {
			return relErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink in quarantine: %s", rel)
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			return infoErr
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("non-regular file in quarantine: %s", rel)
		}
		if rel == marker || allowed[filepath.Clean(rel)] {
			return nil
		}
		moving = append(moving, rel)
		return nil
	})
	if err != nil {
		return err
	}
	if len(moving) == 0 {
		return nil
	}
	if err := os.MkdirAll(keep, 0700); err != nil {
		return err
	}
	for _, rel := range moving {
		from := filepath.Join(dir, rel)
		to := filepath.Join(keep, rel)
		if err := os.MkdirAll(filepath.Dir(to), 0700); err != nil {
			return err
		}
		if _, statErr := os.Lstat(to); statErr == nil {
			continue
		}
		if err := os.Rename(from, to); err != nil {
			return fmt.Errorf("park cleanup file %s: %w", rel, err)
		}
	}
	return nil
}

// restoreParkedFiles puts files this confirm kept back in the video directory.
func restoreParkedFiles(root string, video, item uuid.UUID) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil || realRoot != root {
		return errors.New("cleanup root must be an existing directory without symlinks")
	}
	keep := filepath.Join(root, ".rewind-cleanup-keep", item.String())
	info, err := os.Lstat(keep)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("invalid parked cleanup directory")
	}
	destRoot := filepath.Join(root, video.String())
	var files []string
	err = filepath.WalkDir(keep, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == keep || entry.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(keep, path)
		if relErr != nil {
			return relErr
		}
		if entry.Type()&os.ModeSymlink != 0 || !entry.Type().IsRegular() {
			return fmt.Errorf("unexpected parked file: %s", rel)
		}
		files = append(files, rel)
		return nil
	})
	if err != nil {
		return err
	}
	for _, rel := range files {
		from := filepath.Join(keep, rel)
		to := filepath.Join(destRoot, rel)
		if err := os.MkdirAll(filepath.Dir(to), 0700); err != nil {
			return err
		}
		if _, statErr := os.Lstat(to); statErr == nil {
			return fmt.Errorf("kept file already exists: %s", rel)
		}
		if err := os.Rename(from, to); err != nil {
			return fmt.Errorf("restore kept file %s: %w", rel, err)
		}
	}
	return removeEmptyDirs(keep)
}

func manifestSet(manifest []string) (map[string]bool, error) {
	allowed := make(map[string]bool, len(manifest))
	for _, name := range manifest {
		clean := filepath.Clean(name)
		if filepath.IsAbs(clean) || clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) {
			return nil, fmt.Errorf("invalid cleanup manifest path %q", name)
		}
		allowed[clean] = true
	}
	return allowed, nil
}

func removeEmptyDirs(dir string) error {
	var dirs []string
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			dirs = append(dirs, path)
		}
		return nil
	})
	if err != nil {
		return err
	}
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, path := range dirs {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, fs.ErrExist) {
			if !isDirNotEmpty(err) {
				return err
			}
		}
	}
	return nil
}

func isDirNotEmpty(err error) bool {
	return err != nil && strings.Contains(err.Error(), "not empty")
}

// removeCleanupSnapshot releases only links from the saved manifest. It is
// called after the database has committed the purge; partial runs are retryable.
func removeCleanupSnapshot(root string, item uuid.UUID, manifest []string) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil || resolved != root {
		return errors.New("invalid cleanup root")
	}
	dir := filepath.Join(root, ".rewind-cleanup-snapshots", item.String())
	info, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("invalid cleanup snapshot")
	}
	resolved, err = filepath.EvalSymlinks(dir)
	if err != nil || resolved != dir {
		return errors.New("snapshot traverses a symlink")
	}
	allowed := map[string]bool{}
	for _, name := range manifest {
		clean := filepath.Clean(name)
		if filepath.IsAbs(clean) || clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) {
			return fmt.Errorf("invalid snapshot path %q", name)
		}
		allowed[clean] = true
	}
	var files, dirs []string
	err = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == dir {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink in cleanup snapshot: %s", rel)
		}
		if entry.IsDir() {
			dirs = append(dirs, path)
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || !allowed[rel] {
			return fmt.Errorf("unexpected snapshot entry: %s", rel)
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		return err
	}
	for _, path := range files {
		if err := safeRemove(root, path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, path := range dirs {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if err := os.Remove(dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func removeCleanupMarker(root string, item uuid.UUID) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	dir := filepath.Join(root, ".rewind-cleanup", item.String())
	info, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("invalid quarantine directory")
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || resolved != dir {
		return errors.New("quarantine directory traverses a symlink")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	marker := ".rewind-cleanup-" + item.String()
	if len(entries) == 0 {
		return os.Remove(dir)
	}
	if len(entries) != 1 || entries[0].Name() != marker || !entries[0].Type().IsRegular() {
		return errors.New("quarantine contains unexpected entries")
	}
	path := filepath.Join(dir, marker)
	data, err := os.ReadFile(path)
	if err != nil || string(data) != item.String() {
		return errors.New("quarantine marker is invalid")
	}
	if err := safeRemove(root, path); err != nil {
		return err
	}
	return os.Remove(dir)
}

func removePreparedMarker(root string, video, item uuid.UUID) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	dir := filepath.Join(root, video.String())
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("original source directory is missing")
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || resolved != dir {
		return errors.New("original source directory traverses a symlink")
	}
	path := filepath.Join(dir, ".rewind-cleanup-"+item.String())
	info, err = os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("cleanup marker is invalid")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != item.String() {
		return errors.New("cleanup marker does not match item")
	}
	return safeRemove(root, path)
}
