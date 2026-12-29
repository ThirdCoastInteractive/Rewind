package storage

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"thirdcoast.systems/rewind/internal/db"
)

// OrphanMedia is a media file whose directory has no associated video record.
type OrphanMedia struct {
	Path     string
	Size     int64
	Modified int64
}

func mediaExtension(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp4", ".mkv", ".webm", ".mov", ".avi", ".m4v", ".mpg", ".mpeg", ".ts":
		return true
	}
	return false
}

// ScanOrphanMedia walks the archive and excludes directories belonging to saved videos.
func ScanOrphanMedia(ctx context.Context, q *db.Queries, root string) ([]OrphanMedia, error) {
	paths, err := q.ListArchiveMediaPaths(ctx)
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	knownFiles := map[string]bool{}
	imports, err := q.ListOrphanMediaImports(ctx)
	if err != nil {
		return nil, err
	}
	imported := map[string]*db.ListOrphanMediaImportsRow{}
	for _, row := range imports {
		imported[row.Path] = row
	}
	for _, path := range paths {
		fileRel, fileErr := filepath.Rel(root, path)
		if fileErr == nil && fileRel != ".." && !strings.HasPrefix(fileRel, ".."+string(filepath.Separator)) {
			knownFiles[fileRel] = true
		}
		rel, err := filepath.Rel(root, filepath.Dir(path))
		if err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			known[rel] = true
		}
	}
	var found []OrphanMedia
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if entry.IsDir() && (strings.HasPrefix(entry.Name(), ".") || known[rel]) {
			return filepath.SkipDir
		}
		if knownFiles[rel] || entry.Type()&os.ModeSymlink != 0 || !entry.Type().IsRegular() || !mediaExtension(path) {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if previous := imported[rel]; previous != nil && previous.SizeBytes == info.Size() && previous.ModifiedNs == info.ModTime().UnixNano() {
			return nil
		}
		found = append(found, OrphanMedia{Path: rel, Size: info.Size(), Modified: info.ModTime().UnixNano()})
		return nil
	})
	sort.Slice(found, func(i, j int) bool { return found[i].Path < found[j].Path })
	return found, err
}

// InspectOrphanMedia validates a selected file and confirms its directory remains unregistered.
func InspectOrphanMedia(ctx context.Context, q *db.Queries, root, relative string, size, modified int64) (string, error) {
	if relative == "" || filepath.IsAbs(relative) || filepath.Clean(relative) != relative || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) || !mediaExtension(relative) {
		return "", errors.New("invalid archive path")
	}
	path := root
	for _, part := range strings.Split(relative, string(filepath.Separator)) {
		if strings.HasPrefix(part, ".") {
			return "", errors.New("hidden paths cannot be selected")
		}
		path = filepath.Join(path, part)
		info, err := os.Lstat(path)
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("symbolic links cannot be selected")
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() != size || info.ModTime().UnixNano() != modified {
		return "", errors.New("file changed since the scan")
	}
	imports, err := q.ListOrphanMediaImports(ctx)
	if err != nil {
		return "", err
	}
	for _, previous := range imports {
		if previous.Path == relative && previous.SizeBytes == size && previous.ModifiedNs == modified {
			return "", errors.New("file has already been queued for import")
		}
	}
	paths, err := q.ListArchiveMediaPaths(ctx)
	if err != nil {
		return "", err
	}
	for _, saved := range paths {
		rel, e := filepath.Rel(root, saved)
		dir := filepath.Dir(rel)
		if e == nil && (rel == relative || (dir != "." && (relative == dir || strings.HasPrefix(relative, dir+string(filepath.Separator))))) {
			return "", errors.New("file belongs to a registered video")
		}
	}
	return path, nil
}
