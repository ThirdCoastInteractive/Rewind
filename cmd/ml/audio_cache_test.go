package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func stubWriteWav16k(t *testing.T, fn func(ctx context.Context, videoPath, wavPath string, bounds ...float64) error) {
	t.Helper()
	prev := writeWav16k
	writeWav16k = fn
	t.Cleanup(func() { writeWav16k = prev })
}

func readAudio16kSidecar(t *testing.T, path string) audio16kSidecar {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var side audio16kSidecar
	if err = json.Unmarshal(raw, &side); err != nil {
		t.Fatal(err)
	}
	return side
}

func TestAudioCacheSecondCallDoesNotRewrite(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Log("ffmpeg absent; cache decision uses the extract hook")
	}
	dir := t.TempDir()
	video := filepath.Join(dir, "show.mp4")
	if err := os.WriteFile(video, []byte("source-v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	var calls int
	var part string
	stubWriteWav16k(t, func(_ context.Context, videoPath, wavPath string, bounds ...float64) error {
		calls++
		part = wavPath
		if videoPath != filepath.Clean(video) {
			t.Errorf("video path %s", videoPath)
		}
		if len(bounds) != 0 {
			t.Errorf("full-file cache passed bounds %v", bounds)
		}
		if !strings.HasSuffix(wavPath, ".part.wav") {
			t.Errorf("partial wav %s", wavPath)
		}
		return os.WriteFile(wavPath, []byte("wav-bytes"), 0o644)
	})
	first, err := cachedFullWav16k(context.Background(), video)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, audio16kWavName)
	if first != want {
		t.Fatalf("cache path %s", first)
	}
	body, err := os.ReadFile(first)
	if err != nil || string(body) != "wav-bytes" {
		t.Fatalf("cached wav %q err=%v", body, err)
	}
	if _, err = os.Stat(part); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial wav left behind: %v", err)
	}
	past := time.Now().Add(-2 * time.Hour)
	if err = os.Chtimes(first, past, past); err != nil {
		t.Fatal(err)
	}
	marked, err := os.Stat(first)
	if err != nil {
		t.Fatal(err)
	}
	second, err := cachedFullWav16k(context.Background(), video)
	if err != nil {
		t.Fatal(err)
	}
	if second != first || calls != 1 {
		t.Fatalf("second=%s calls=%d", second, calls)
	}
	after, err := os.Stat(first)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(marked.ModTime()) || after.Size() != marked.Size() {
		t.Fatalf("wav rewritten: mtime %s -> %s size %d -> %d", marked.ModTime(), after.ModTime(), marked.Size(), after.Size())
	}
	src, err := os.Stat(video)
	if err != nil {
		t.Fatal(err)
	}
	side := readAudio16kSidecar(t, filepath.Join(dir, audio16kSidecarName))
	if !audio16kSidecarMatches(side, filepath.Clean(video), src) {
		t.Fatalf("sidecar %+v", side)
	}
}

func TestAudioCacheChangedSizeRegenerates(t *testing.T) {
	dir := t.TempDir()
	video := filepath.Join(dir, "show.mp4")
	if err := os.WriteFile(video, []byte("source-v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(video)
	if err != nil {
		t.Fatal(err)
	}
	clean := filepath.Clean(video)
	match := audio16kSidecar{SourcePath: clean, Size: info.Size(), ModTime: info.ModTime().UnixNano()}
	if !audio16kSidecarMatches(match, clean, info) {
		t.Fatal("fresh sidecar did not match")
	}
	match.Size--
	if audio16kSidecarMatches(match, clean, info) {
		t.Fatal("changed source size still matched")
	}
	var calls int
	stubWriteWav16k(t, func(_ context.Context, _, wavPath string, _ ...float64) error {
		calls++
		return os.WriteFile(wavPath, []byte("wav-"+string(rune('0'+calls))), 0o644)
	})
	if _, err = cachedFullWav16k(context.Background(), video); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(video, []byte("source-v1-longer"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := cachedFullWav16k(context.Background(), video)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("extract calls = %d, want 2", calls)
	}
	src, err := os.Stat(video)
	if err != nil {
		t.Fatal(err)
	}
	side := readAudio16kSidecar(t, filepath.Join(dir, audio16kSidecarName))
	if side.Size != src.Size() || side.Size == int64(len("source-v1")) || side.SourcePath != clean || side.ModTime != src.ModTime().UnixNano() {
		t.Fatalf("sidecar %+v source size %d", side, src.Size())
	}
	if got != filepath.Join(dir, audio16kWavName) {
		t.Fatalf("path %s", got)
	}
}

func TestAudioCacheBoundedExtractIsNotCachePath(t *testing.T) {
	dir := t.TempDir()
	video := filepath.Join(dir, "clip.mp4")
	cache := filepath.Join(dir, audio16kWavName)
	slice := filepath.Join(dir, "slice.wav")
	if path, ok := audioCachePathFor(video, 12.5, 42.5); ok || path != "" {
		t.Fatalf("bounded extract selected cache %q ok=%v", path, ok)
	}
	if path, ok := audioCachePathFor(""); ok || path != "" {
		t.Fatalf("empty path selected cache %q", path)
	}
	path, ok := audioCachePathFor(video)
	if !ok || path != cache {
		t.Fatalf("full-file cache %q ok=%v", path, ok)
	}
	args := extractWav16kArgs(video, slice, 12.5, 42.5)
	if args[len(args)-1] != slice || args[len(args)-1] == cache {
		t.Fatalf("bounded args end at %q", args[len(args)-1])
	}
	full := extractWav16kArgs(video, filepath.Join(dir, ".rewind-audio-16k.1.part.wav"))
	for _, arg := range full {
		if arg == "-ss" || arg == "-t" {
			t.Fatalf("full-file args include a slice: %v", full)
		}
	}
	if full[len(full)-1] == cache {
		t.Fatal("fill args publish the cache path before rename")
	}
	if !strings.HasSuffix(full[len(full)-1], ".part.wav") {
		t.Fatalf("fill dest %q", full[len(full)-1])
	}
}

func TestAudioCacheRejectsUnusableSource(t *testing.T) {
	calls := 0
	stubWriteWav16k(t, func(context.Context, string, string, ...float64) error {
		calls++
		return nil
	})
	if _, err := cachedFullWav16k(context.Background(), " "); err == nil || !strings.Contains(err.Error(), "media path is empty") {
		t.Fatalf("empty: %v", err)
	}
	missing := filepath.Join(t.TempDir(), "missing.mp4")
	if _, err := cachedFullWav16k(context.Background(), missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing: %v", err)
	}
	dir := t.TempDir()
	if _, err := cachedFullWav16k(context.Background(), dir); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("directory: %v", err)
	}
	if calls != 0 {
		t.Fatalf("extract ran %d times", calls)
	}
}

func TestAudioCacheEnvRootUsesDownloadsDir(t *testing.T) {
	t.Setenv("DOWNLOADS_DIR", filepath.Join(t.TempDir(), "downloads"))
	root := os.Getenv("DOWNLOADS_DIR")
	got := envWithAudioRoot([]string{"PATH=/bin", "DIARIZE_AUDIO_ROOT="}, "DIARIZE_AUDIO_ROOT")
	if len(got) != 2 || got[1] != "DIARIZE_AUDIO_ROOT="+root {
		t.Fatalf("env %#v", got)
	}
	kept := envWithAudioRoot([]string{"AUDIO_EVENTS_AUDIO_ROOT=/keep"}, "AUDIO_EVENTS_AUDIO_ROOT")
	if len(kept) != 1 || kept[0] != "AUDIO_EVENTS_AUDIO_ROOT=/keep" {
		t.Fatalf("explicit root replaced: %#v", kept)
	}
}
