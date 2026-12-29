package ingest

import (
	"os"
	"path/filepath"
	"strings"
)

// AssetFileState is one derived file next to a video.
type AssetFileState struct {
	Status string // ready, source, missing, partial
	Detail string
}

// DerivedAssetFiles reports streams, thumbnail, preview, seek, and waveform
// from the archive directory. streams is "source" when the master file is
// present and streams/manifest.json is not.
func DerivedAssetFiles(videoPath, videoID string) map[string]AssetFileState {
	out := make(map[string]AssetFileState)
	for _, scope := range AssetScopes {
		if scope.PresenceFile != "" {
			out[scope.Name] = AssetFileState{Status: "missing"}
		}
	}
	videoPath = strings.TrimSpace(videoPath)
	if videoPath == "" {
		return out
	}
	status := verifyAllAssetStatus(videoPath, videoID, nil, nil)
	for _, scope := range AssetScopes {
		if state := VerifiedAssetState(scope.Name, status[scope.Name]); state != "" && scope.PresenceFile != "" {
			out[scope.Name] = AssetFileState{Status: state}
			if scope.Name == "streams" {
				if state == "ready" {
					out[scope.Name] = AssetFileState{Status: state, Detail: scope.FilePath(filepath.Dir(videoPath), videoID)}
				}
				if state == "source" {
					out[scope.Name] = AssetFileState{Status: state, Detail: "playback uses the source file"}
				}
			}
			if state == "partial" && scope.Name == "seek" {
				out[scope.Name] = AssetFileState{Status: state, Detail: "some seek levels are missing"}
			}
		}
	}
	return out
}

func streamFileState(dir string, masterPresent bool) string {
	if !masterPresent {
		return "missing"
	}
	if info, err := os.Stat(filepath.Join(dir, "streams", "manifest.json")); err == nil && !info.IsDir() {
		return "ready"
	}
	return "source"
}

// VerifiedAssetState reads both fresh verifier output and its stored JSON form.
func VerifiedAssetState(scope string, raw any) string {
	if scope == "streams" {
		if state, ok := raw.(string); ok && (state == "source" || state == "ready" || state == "missing") {
			return state
		}
	}
	if ok, known := raw.(bool); known {
		if !ok {
			return "missing"
		}
		// Legacy boolean seek results do not identify the checked levels.
		if scope == "seek" {
			return "unverified"
		}
		return "ready"
	}
	if scope != "seek" {
		return ""
	}
	var levels map[string]bool
	switch values := raw.(type) {
	case map[string]bool:
		levels = values
	case map[string]any:
		levels = make(map[string]bool, len(values))
		for name, value := range values {
			levels[name], _ = value.(bool)
		}
	default:
		return ""
	}
	ready := 0
	for _, ok := range levels {
		if ok {
			ready++
		}
	}
	if ready == 0 {
		return "missing"
	}
	for _, level := range seekLevelsFromEnv() {
		if !levels[level.Name] {
			return "partial"
		}
	}
	if ready < len(levels) {
		return "partial"
	}
	return "ready"
}

// FaststartKnown reports whether an MP4 has its moov atom first.
// known is false while a normalize tmp for this path is still on disk,
// so a caller does not scan a file that is being rewritten.
func FaststartKnown(videoPath string) (faststart bool, known bool) {
	videoPath = strings.TrimSpace(videoPath)
	if videoPath == "" {
		return false, false
	}
	if st, err := os.Stat(videoPath + ".normalize.tmp.mp4"); err == nil && st.Size() > 0 {
		return false, false
	}
	if strings.ToLower(filepath.Ext(videoPath)) != ".mp4" {
		return false, true
	}
	return mp4HasFaststart(videoPath), true
}
