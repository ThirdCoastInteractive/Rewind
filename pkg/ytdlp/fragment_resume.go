package ytdlp

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var interruptedFragmentName = regexp.MustCompile(`^(.+\.part)-Frag[0-9]+\.part$`)

// clearInterruptedFragments discards only an unfinished native HLS fragment.
// Mux can reject Range requests for these files with HTTP 416 after a restart.
// Keep the assembled .part and its .ytdl checkpoint so completed fragments are
// resumed, while the single interrupted fragment is fetched in full.
func clearInterruptedFragments(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		match := interruptedFragmentName.FindStringSubmatch(entry.Name())
		if match == nil || !entry.Type().IsRegular() {
			continue
		}
		assembled := filepath.Join(dir, match[1])
		checkpoint := strings.TrimSuffix(assembled, ".part") + ".ytdl"
		if !regularResumeFile(assembled) || !regularResumeFile(checkpoint) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

func regularResumeFile(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}
