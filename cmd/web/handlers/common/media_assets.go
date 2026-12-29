package common

import (
	"os"
	"path/filepath"
	"strings"

	"thirdcoast.systems/rewind/internal/ingest"
)

// MediaAssetStates reads the ingest verification saved with the video. Older
// archives use a cheap presence check until their next verification.
func MediaAssetStates(videoPath, videoID string, verified map[string]any) map[string]string {
	states := map[string]string{}
	if strings.TrimSpace(videoPath) == "" || strings.TrimSpace(videoID) == "" {
		return states
	}
	dir := filepath.Dir(videoPath)
	for _, scope := range ingest.AssetScopes {
		path := scope.FilePath(dir, videoID)
		if path == "" {
			continue
		}
		state := ingest.VerifiedAssetState(scope.Name, verified[scope.Name])
		if state == "" {
			state = "missing"
			if info, err := os.Stat(path); err == nil && !info.IsDir() {
				state = "ready"
				if scope.Name == "seek" || scope.Name == "waveform" {
					state = "unverified"
				}
			} else if scope.Name == "streams" {
				if master, err := os.Stat(videoPath); err == nil && master.Mode().IsRegular() {
					state = "source"
				}
			}
		}
		states[scope.Name] = state
	}
	return states
}
