package ingest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestVerifySeekLevelsRejectsMissingLaterSheetAndChangedConfig(t *testing.T) {
	dir := t.TempDir()
	level := seekBaseLevels[0]
	levelDir := filepath.Join(dir, "seek", "levels", level.Name)
	if err := os.MkdirAll(levelDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := writeSeekManifest(filepath.Join(dir, "seek", "seek.json"), []seekLevelSpec{level}); err != nil {
		t.Fatal(err)
	}
	if err := writeSeekVTT(filepath.Join(levelDir, "seek.vtt"), level, 3601); err != nil {
		t.Fatal(err)
	}
	writeMinimalJPEG(t, filepath.Join(levelDir, "seek-000.jpg"))
	check := func(want bool) {
		t.Helper()
		got, err := verifySeekLevels(filepath.Join(dir, "video.mp4"), []seekLevelSpec{level}, 3601)
		if err != nil || got[level.Name] != want {
			t.Fatalf("valid=%v err=%v want=%v", got, err, want)
		}
	}
	check(false)
	writeMinimalJPEG(t, filepath.Join(levelDir, "seek-001.jpg"))
	check(true)
	if err := os.WriteFile(filepath.Join(levelDir, "seek-001.jpg"), []byte{0xff, 0xd8, 0, 0}, 0644); err != nil {
		t.Fatal(err)
	}
	check(false)
	writeMinimalJPEG(t, filepath.Join(levelDir, "seek-001.jpg"))
	level.ThumbWidth++
	check(false)
	level = seekBaseLevels[0]
	if err := writeSeekVTT(filepath.Join(levelDir, "seek.vtt"), level, 3600); err != nil {
		t.Fatal(err)
	}
	check(false)
}

func TestVerifySeekLevelsReportsMissingConfiguredLevel(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "seek"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := writeSeekManifest(filepath.Join(dir, "seek", "seek.json"), seekBaseLevels[:1]); err != nil {
		t.Fatal(err)
	}
	got, err := verifySeekLevels(filepath.Join(dir, "video.mp4"), seekBaseLevels, 30)
	if err != nil || len(got) != len(seekBaseLevels) || got["medium"] || got["fine"] {
		t.Fatalf("levels=%v err=%v", got, err)
	}
}

func TestEnsureSeekAssetsResumesAfterPublishedLevel(t *testing.T) {
	dir := t.TempDir()
	duration := int32(30)
	calls := []string{}
	_, err := ensureSeekAssetsWithRunner(context.Background(), "source", dir, &duration, func(_ context.Context, _ string, lvl seekLevelSpec, pattern string) error {
		calls = append(calls, lvl.Name)
		if lvl.Name == "medium" {
			return context.Canceled
		}
		writeMinimalJPEG(t, fmt.Sprintf(pattern, 0))
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("first run err=%v", err)
	}
	if !verifySeekLevel(filepath.Join(dir, "seek"), seekBaseLevels[0], 30) {
		t.Fatal("completed coarse level was not published")
	}
	calls = nil
	_, err = ensureSeekAssetsWithRunner(context.Background(), "source", dir, &duration, func(_ context.Context, _ string, lvl seekLevelSpec, pattern string) error {
		calls = append(calls, lvl.Name)
		writeMinimalJPEG(t, fmt.Sprintf(pattern, 0))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || calls[0] != "medium" || calls[1] != "fine" {
		t.Fatalf("resumed levels=%v", calls)
	}
}
