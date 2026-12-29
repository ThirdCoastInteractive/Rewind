package analysisreset

import (
	"os"
	"path/filepath"
	"strings"
)

// RemoveCaptionSidecars deletes generated caption files for one video.
// It only removes files in dir whose name is "{videoID}.captions.*.vtt".
// The video file, seek images, and anything in a subdirectory stay.
func RemoveCaptionSidecars(dir, videoID string) (int, error) {
	dir = strings.TrimSpace(dir)
	videoID = strings.TrimSpace(videoID)
	if dir == "" || videoID == "" {
		return 0, nil
	}
	prefix := videoID + ".captions."
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	root := filepath.Clean(dir)
	removed := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(strings.ToLower(name), ".vtt") {
			continue
		}
		path := filepath.Join(root, name)
		if filepath.Clean(filepath.Dir(path)) != root {
			continue
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return removed, err
		}
		removed++
	}
	return removed, nil
}
