package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	audio16kWavName     = ".rewind-audio-16k.wav"
	audio16kSidecarName = ".rewind-audio-16k.json"
)

// writeWav16k is the full-file decode used to fill the cache. Tests replace it.
var writeWav16k = extractWav16k

var audio16kLocks sync.Map

type audio16kSidecar struct {
	SourcePath string `json:"source_path"`
	Size       int64  `json:"size"`
	ModTime    int64  `json:"modtime"`
}

// audioCachePathFor is the shared full-file wav for videoPath.
// Any bounds mean a private extract, which must not use this path.
func audioCachePathFor(videoPath string, bounds ...float64) (string, bool) {
	if len(bounds) != 0 {
		return "", false
	}
	videoPath = strings.TrimSpace(videoPath)
	if videoPath == "" {
		return "", false
	}
	return filepath.Join(filepath.Dir(filepath.Clean(videoPath)), audio16kWavName), true
}

// cachedFullWav16k returns {videoDir}/.rewind-audio-16k.wav for a regular file.
// Callers must not remove it. A changed source path, size, or mtime rebuilds it
// by renaming a *.part.wav into place. Empty, missing, and non-regular paths
// return the existing media-path error and do not run ffmpeg.
func cachedFullWav16k(ctx context.Context, videoPath string) (string, error) {
	videoPath = strings.TrimSpace(videoPath)
	if videoPath == "" {
		return "", fmt.Errorf("media path is empty")
	}
	videoPath = filepath.Clean(videoPath)
	info, err := os.Stat(videoPath)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("media path is not a regular file")
	}
	dir := filepath.Dir(videoPath)
	wavPath := filepath.Join(dir, audio16kWavName)
	sidePath := filepath.Join(dir, audio16kSidecarName)
	mu := audio16kLock(dir)
	mu.Lock()
	defer mu.Unlock()

	info, err = os.Stat(videoPath)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("media path is not a regular file")
	}
	if audio16kReusable(wavPath, sidePath, videoPath, info) {
		return wavPath, nil
	}

	part, err := os.CreateTemp(dir, ".rewind-audio-16k.*.part.wav")
	if err != nil {
		return "", err
	}
	partPath := part.Name()
	if err = part.Close(); err != nil {
		_ = os.Remove(partPath)
		return "", err
	}
	if err = writeWav16k(ctx, videoPath, partPath); err != nil {
		_ = os.Remove(partPath)
		return "", err
	}
	partInfo, err := os.Stat(partPath)
	if err != nil || !partInfo.Mode().IsRegular() || partInfo.Size() == 0 {
		_ = os.Remove(partPath)
		if err != nil {
			return "", err
		}
		return "", fmt.Errorf("audio cache: extract wrote an empty wav")
	}
	after, err := os.Stat(videoPath)
	if err != nil {
		_ = os.Remove(partPath)
		return "", err
	}
	if !after.Mode().IsRegular() || after.Size() != info.Size() || after.ModTime().UnixNano() != info.ModTime().UnixNano() {
		_ = os.Remove(partPath)
		return "", fmt.Errorf("audio cache: source changed during extract")
	}
	if err = replaceFile(partPath, wavPath); err != nil {
		return "", err
	}
	if err = writeAudio16kSidecar(sidePath, videoPath, after); err != nil {
		return "", err
	}
	return wavPath, nil
}

func audio16kLock(dir string) *sync.Mutex {
	if v, ok := audio16kLocks.Load(dir); ok {
		return v.(*sync.Mutex)
	}
	mu := &sync.Mutex{}
	actual, _ := audio16kLocks.LoadOrStore(dir, mu)
	return actual.(*sync.Mutex)
}

func audio16kSidecarMatches(side audio16kSidecar, videoPath string, info os.FileInfo) bool {
	return side.SourcePath == videoPath && side.Size == info.Size() && side.ModTime == info.ModTime().UnixNano()
}

func audio16kReusable(wavPath, sidePath, videoPath string, info os.FileInfo) bool {
	wavInfo, err := os.Stat(wavPath)
	if err != nil || !wavInfo.Mode().IsRegular() || wavInfo.Size() == 0 {
		return false
	}
	raw, err := os.ReadFile(sidePath)
	if err != nil {
		return false
	}
	var side audio16kSidecar
	if err = json.Unmarshal(raw, &side); err != nil {
		return false
	}
	return audio16kSidecarMatches(side, videoPath, info)
}

func writeAudio16kSidecar(path, videoPath string, info os.FileInfo) error {
	body, err := json.Marshal(audio16kSidecar{
		SourcePath: videoPath,
		Size:       info.Size(),
		ModTime:    info.ModTime().UnixNano(),
	})
	if err != nil {
		return err
	}
	part := path + ".part"
	if err = os.WriteFile(part, body, 0o644); err != nil {
		return err
	}
	return replaceFile(part, path)
}

func replaceFile(src, dst string) error {
	if _, err := os.Stat(dst); err == nil {
		if err = os.Remove(dst); err != nil {
			_ = os.Remove(src)
			return err
		}
	}
	if err := os.Rename(src, dst); err != nil {
		_ = os.Remove(src)
		return err
	}
	return nil
}

// envWithAudioRoot sets key to DOWNLOADS_DIR when the sidecar would otherwise
// only accept a temp wav. An explicit non-empty value is left alone.
func envWithAudioRoot(env []string, key string) []string {
	root := envOr("DOWNLOADS_DIR", "/downloads")
	out := make([]string, 0, len(env)+1)
	seen := false
	for _, entry := range env {
		name, value, ok := strings.Cut(entry, "=")
		if ok && name == key {
			if strings.TrimSpace(value) != "" {
				seen = true
				out = append(out, entry)
			}
			continue
		}
		out = append(out, entry)
	}
	if !seen {
		out = append(out, key+"="+root)
	}
	return out
}
