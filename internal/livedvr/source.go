package livedvr

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// LocalSource resolves only a publisher-owned recording in this video's
// local directory. Never accept an arbitrary absolute database path or copy
// a growing stream to temporary storage to read a short clip.
func LocalSource(videoID, path string) (string, error) {
	invalid := errors.New("invalid local DVR source")
	if plugin.LiveIngest() != nil || !IsPreview(videoID, path) || !filepath.IsAbs(path) {
		return "", invalid
	}
	id, err := uuid.Parse(videoID)
	if err != nil || id.String() != videoID {
		return "", invalid
	}
	job, err := uuid.Parse(strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), videoID+".live-"), ".ts"))
	if err != nil {
		return "", invalid
	}
	dir, err := plugin.VideoDir(videoID)
	if err != nil || path != filepath.Join(dir, Name(videoID, job.String())) {
		return "", invalid
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return "", invalid
	}
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return "", invalid
	}
	return path, nil
}
