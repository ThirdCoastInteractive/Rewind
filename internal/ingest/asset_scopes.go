package ingest

import (
	"path/filepath"
	"strings"
)

// AssetScope is one operation a video asset job can run. File scopes are
// reported by get_video_assets and have a row on the video processing page.
// Captions use the transcript controls and have no derived file row.
type AssetScope struct {
	Name, Label, Icon, Help, Signal string
	// PresenceFile is the inexpensive presence check used while rendering a page.
	PresenceFile string
}

// AssetScopes is in worker order. A full pass publishes the stream manifest
// first and defers the expensive seek sheets until after the other assets.
var AssetScopes = []AssetScope{
	{"streams", "Stream manifest", "film", "List of extra downloaded qualities.", "_regenStreams", "streams/manifest.json"},
	{"thumbnail", "Thumbnail", "image", "Poster image used on the library card.", "_regenThumb", "{id}.thumbnail.jpg"},
	{"preview", "Preview", "film", "Short silent preview clip.", "_regenPreview", "{id}.preview.mp4"},
	{"waveform", "Waveform", "wave-square", "Audio peaks for the editor.", "_regenWaveform", "waveform/waveform.json"},
	{Name: "captions", Label: "Captions", Signal: "_regenCaptions"},
	{"seek", "Seek sprites", "grip", "Storyboard used while scrubbing the timeline.", "_regenSeek", "seek/levels/coarse/seek-000.jpg"},
}

// FilePath returns a representative file, or an empty path for transcript work.
func (scope AssetScope) FilePath(dir, videoID string) string {
	if scope.PresenceFile == "" {
		return ""
	}
	return filepath.Join(dir, strings.ReplaceAll(scope.PresenceFile, "{id}", videoID))
}

func AssetScopeNames() []string {
	names := make([]string, 0, len(AssetScopes))
	for _, scope := range AssetScopes {
		names = append(names, scope.Name)
	}
	return names
}
