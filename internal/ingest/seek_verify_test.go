package ingest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSeekJobSkippedLevelIsNotSuccess(t *testing.T) {
	dir := t.TempDir()
	duration := int32(30)
	succeeded, err := finishSeekAssets(context.Background(), "source", dir, &duration, func(_ context.Context, _ string, lvl seekLevelSpec, pattern string) error {
		if lvl.Name == "fine" {
			return nil
		}
		writeMinimalJPEG(t, fmt.Sprintf(pattern, 0))
		return nil
	})
	if succeeded {
		t.Fatal("skipped level counted as success")
	}
	if err == nil || !strings.Contains(err.Error(), "fine") {
		t.Fatalf("err=%v, want the skipped level name", err)
	}
	manifest, mErr := loadSeekManifest(filepath.Join(dir, "seek", "seek.json"))
	if mErr != nil {
		t.Fatal(mErr)
	}
	for _, lvl := range manifest.Levels {
		if lvl.Name == "fine" {
			t.Fatal("unverified fine level was written to the manifest")
		}
	}
}

func TestValidateSeekSheetSetRejectsTruncatedJPEG(t *testing.T) {
	dir := t.TempDir()
	level := seekBaseLevels[0]
	path := filepath.Join(dir, "seek-000.jpg")
	if err := os.WriteFile(path, []byte{0xff, 0xd8, 0x00, 0x00}, 0644); err != nil {
		t.Fatal(err)
	}
	if err := validateSeekSheetSet(dir, level, 30); err == nil {
		t.Fatal("truncated jpeg was accepted")
	}
	writeMinimalJPEG(t, path)
	if err := validateSeekSheetSet(dir, level, 30); err != nil {
		t.Fatal(err)
	}
}

func TestCatchupAndGeneratorShareKnownSeekDuration(t *testing.T) {
	dir := t.TempDir()
	duration := int32(30)
	known := seekCheckDuration(&duration)
	if known != 30 || seekCheckDuration(nil) != 0 {
		t.Fatalf("known duration=%v", known)
	}
	for _, level := range seekBaseLevels {
		levelDir := filepath.Join(dir, "seek", filepath.Dir(filepath.FromSlash(level.VTTPath)))
		if err := os.MkdirAll(levelDir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := writeSeekVTT(filepath.Join(levelDir, "seek.vtt"), level, known); err != nil {
			t.Fatal(err)
		}
		writeMinimalJPEG(t, filepath.Join(levelDir, "seek-000.jpg"))
	}
	if err := writeSeekManifest(filepath.Join(dir, "seek", "seek.json"), seekBaseLevels); err != nil {
		t.Fatal(err)
	}
	video := filepath.Join(dir, "video.mp4")
	got, err := verifySeekAssetsDetailed(video, known)
	if err != nil {
		t.Fatal(err)
	}
	for _, level := range seekBaseLevels {
		if !got[level.Name] {
			t.Fatalf("level %s failed at the known duration %#v", level.Name, got)
		}
	}
	drifted, err := verifySeekAssetsDetailed(video, known+0.003)
	if err != nil {
		t.Fatal(err)
	}
	for _, level := range seekBaseLevels {
		if drifted[level.Name] {
			t.Fatalf("level %s passed a 3ms duration drift", level.Name)
		}
	}
}
