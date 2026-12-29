package ingest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func seedSeekPreservationFixture(t *testing.T) (string, string, string) {
	t.Helper()
	videoDir := t.TempDir()
	seekDir := filepath.Join(videoDir, "seek")
	coarseDir := filepath.Join(seekDir, "levels", "coarse")
	for _, level := range seekBaseLevels[1:] {
		levelDir := filepath.Dir(filepath.Join(seekDir, filepath.FromSlash(level.VTTPath)))
		writeAssetFixture(t, filepath.Join(levelDir, "seek-000.jpg"), []byte{0xff, 0xd8, 0xff, 0xd9})
		if err := writeSeekVTT(filepath.Join(levelDir, "seek.vtt"), level, 30); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeSeekManifest(filepath.Join(seekDir, "seek.json"), seekBaseLevels); err != nil {
		t.Fatal(err)
	}
	oldVTT := filepath.Join(coarseDir, "seek.vtt")
	oldExtraSprite := filepath.Join(coarseDir, "seek-001.jpg")
	writeAssetFixture(t, oldVTT, []byte("prior coarse VTT"))
	writeAssetFixture(t, oldExtraSprite, []byte("prior extra sprite"))
	return videoDir, oldVTT, oldExtraSprite
}

func TestEnsureSeekAssetsGenerationFailurePreservesExistingLevelFiles(t *testing.T) {
	videoDir, oldVTT, oldExtraSprite := seedSeekPreservationFixture(t)
	duration := int32(30)
	_, err := ensureSeekAssetsWithRunner(context.Background(), "source.mp4", videoDir, &duration,
		func(_ context.Context, _ string, _ seekLevelSpec, pattern string) error {
			if err := os.WriteFile(filepath.Join(filepath.Dir(pattern), "seek-000.jpg"), []byte("partial staged sprite"), 0644); err != nil {
				return err
			}
			return errors.New("simulated ffmpeg failure")
		})
	if err == nil {
		t.Fatal("expected staged seek generation to fail")
	}
	assertAssetFixture(t, oldVTT, []byte("prior coarse VTT"))
	assertAssetFixture(t, oldExtraSprite, []byte("prior extra sprite"))
	if _, err := os.Stat(filepath.Join(filepath.Dir(oldVTT), "seek-000.jpg")); !os.IsNotExist(err) {
		t.Fatalf("failed staged sprite was published: %v", err)
	}
}

func TestEnsureSeekAssetsCancellationPreservesExistingLevelFiles(t *testing.T) {
	videoDir, oldVTT, oldExtraSprite := seedSeekPreservationFixture(t)
	duration := int32(30)
	ctx, cancel := context.WithCancel(context.Background())
	_, err := ensureSeekAssetsWithRunner(ctx, "source.mp4", videoDir, &duration,
		func(_ context.Context, _ string, _ seekLevelSpec, pattern string) error {
			if err := os.WriteFile(filepath.Join(filepath.Dir(pattern), "seek-000.jpg"), []byte("partial staged sprite"), 0644); err != nil {
				return err
			}
			cancel()
			return nil
		})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("ensure error = %v, want context.Canceled", err)
	}
	assertAssetFixture(t, oldVTT, []byte("prior coarse VTT"))
	assertAssetFixture(t, oldExtraSprite, []byte("prior extra sprite"))
	if _, err := os.Stat(filepath.Join(filepath.Dir(oldVTT), "seek-000.jpg")); !os.IsNotExist(err) {
		t.Fatalf("cancelled staged sprite was published: %v", err)
	}
}

func TestEnsureSeekAssetsIncompleteSuccessfulOutputPreservesExistingLevelFiles(t *testing.T) {
	videoDir, oldVTT, oldExtraSprite := seedSeekPreservationFixture(t)
	duration := int32(3601) // 121 coarse cues require two 120-cell sheets.
	_, err := ensureSeekAssetsWithRunner(context.Background(), "source.mp4", videoDir, &duration,
		func(_ context.Context, _ string, _ seekLevelSpec, pattern string) error {
			// Simulate an encoder that returned success but wrote only one of two required sheets.
			return os.WriteFile(filepath.Join(filepath.Dir(pattern), "seek-000.jpg"), []byte("incomplete output"), 0644)
		})
	if err == nil {
		t.Fatal("expected incomplete successful output to fail validation")
	}
	assertAssetFixture(t, oldVTT, []byte("prior coarse VTT"))
	assertAssetFixture(t, oldExtraSprite, []byte("prior extra sprite"))
	if _, err := os.Stat(filepath.Join(filepath.Dir(oldVTT), "seek-000.jpg")); !os.IsNotExist(err) {
		t.Fatalf("incomplete staged sprite set was published: %v", err)
	}
}

func TestEnsureSeekAssetsSuccessfulRepairRetainsExtraSprites(t *testing.T) {
	videoDir, _, oldExtraSprite := seedSeekPreservationFixture(t)
	duration := int32(30)
	generated := []byte{0xff, 0xd8, 0xff, 0xd9}
	changed, err := ensureSeekAssetsWithRunner(context.Background(), "source.mp4", videoDir, &duration,
		func(_ context.Context, _ string, _ seekLevelSpec, pattern string) error {
			return os.WriteFile(filepath.Join(filepath.Dir(pattern), "seek-000.jpg"), generated, 0644)
		})
	if err != nil {
		t.Fatalf("ensure seek assets: %v", err)
	}
	if !changed {
		t.Fatal("ensure seek assets reported no change")
	}
	assertAssetFixture(t, filepath.Join(filepath.Dir(oldExtraSprite), "seek-000.jpg"), generated)
	assertAssetFixture(t, oldExtraSprite, []byte("prior extra sprite"))
	if got, err := os.ReadFile(filepath.Join(filepath.Dir(oldExtraSprite), "seek.vtt")); err != nil || string(got) == "prior coarse VTT" {
		t.Fatalf("coarse VTT was not updated: content=%q err=%v", got, err)
	}
}
