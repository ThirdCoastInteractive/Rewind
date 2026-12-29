package storage

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// FileSplit is the source-file set and the generated-file set for one video directory.
type FileSplit struct {
	Source         []string
	SourceBytes    int64
	Generated      []string
	GeneratedBytes int64
}

// ClassifyVideoFiles walks the video directory and splits regular files into
// the source file and files Rewind generated. Export files outside the
// directory are neither.
func ClassifyVideoFiles(root string, id string, videoPath string) (FileSplit, error) {
	var split FileSplit
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return split, err
	}
	videoDir := filepath.Join(rootAbs, id)
	st, err := os.Lstat(videoDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return split, nil
		}
		return split, err
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return split, errors.New("video directory is not a directory")
	}
	err = filepath.WalkDir(videoDir, func(filePath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, fs.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if d.Type()&os.ModeSymlink != 0 || d.IsDir() {
			return nil
		}
		info, e := d.Info()
		if e != nil {
			return e
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		rel, e := filepath.Rel(videoDir, filePath)
		if e != nil {
			return e
		}
		if isCleanupMarker(rel) {
			return nil
		}
		if isSourceRel(id, rel, videoPath) {
			split.Source = append(split.Source, filePath)
			split.SourceBytes += info.Size()
			return nil
		}
		split.Generated = append(split.Generated, filePath)
		split.GeneratedBytes += info.Size()
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return FileSplit{}, err
	}
	return split, nil
}

func isCleanupMarker(rel string) bool {
	return strings.HasPrefix(filepath.Base(rel), ".rewind-cleanup-")
}

// isSourceRel reports whether a path inside the video directory is the source
// file rather than a file Rewind generated.
func isSourceRel(videoID, rel, videoPath string) bool {
	rel = filepath.ToSlash(filepath.Clean(rel))
	if rel == "." || rel == "" || rel == ".." || strings.HasPrefix(rel, "../") {
		return false
	}
	base := path.Base(rel)
	if base == videoID+".info.json" || base == videoID+".segment-capture.json" {
		return true
	}
	if strings.HasPrefix(base, videoID+".video.") || strings.HasPrefix(base, videoID+".src_thumbnail.") {
		return true
	}
	if rel == "streams" || strings.HasPrefix(rel, "streams/") {
		return true
	}
	if strings.TrimSpace(videoPath) != "" {
		vp := filepath.ToSlash(filepath.Clean(videoPath))
		if vp == rel || strings.HasSuffix(vp, "/"+rel) {
			return true
		}
	}
	return false
}

func manifestClears(videoID, videoPath string, rels []string) (clearSource, clearGenerated bool) {
	for _, rel := range rels {
		if isCleanupMarker(rel) {
			continue
		}
		if isSourceRel(videoID, rel, videoPath) {
			clearSource = true
			continue
		}
		clearGenerated = true
	}
	return clearSource, clearGenerated
}
