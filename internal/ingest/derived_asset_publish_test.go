package ingest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func writeAssetFixture(t *testing.T, path string, content []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0644); err != nil {
		t.Fatal(err)
	}
}

func assertAssetFixture(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("prior asset %q was not preserved: %v", path, err)
	}
	if string(got) != string(want) {
		t.Fatalf("prior asset %q changed: got %q want %q", path, got, want)
	}
}

func TestForcedAssetRegenerationPreservesExistingAssetsOnFailure(t *testing.T) {
	videoDir := t.TempDir()
	videoID := "fixture-video"
	old := []byte("existing derived asset")
	preview := filepath.Join(videoDir, videoID+".preview.mp4")
	thumb := filepath.Join(videoDir, videoID+".thumbnail.jpg")
	seek := filepath.Join(videoDir, "seek", "levels", "coarse", "seek-000.jpg")
	waveform := filepath.Join(videoDir, "waveform", "peaks.i16")
	preservedPaths := []string{preview, thumb, seek, waveform}
	for _, variant := range thumbnailVariants {
		preservedPaths = append(preservedPaths, thumbnailVariantPath(videoDir, videoID, variant.Label))
	}
	for _, path := range preservedPaths {
		writeAssetFixture(t, path, old)
	}
	duration := int32(12)

	if err := generateVideoPreview(context.Background(), "", videoDir, videoID, true); err == nil {
		t.Fatal("preview generation with missing source succeeded")
	}
	if _, err := generateVideoThumbnail(context.Background(), "", videoDir, videoID, true); err == nil {
		t.Fatal("thumbnail generation with missing source succeeded")
	}
	if _, err := generateVideoSeekAssets(context.Background(), "", videoDir, videoID, &duration, true); err == nil {
		t.Fatal("seek generation with missing source succeeded")
	}
	if _, err := generateVideoWaveform(context.Background(), "", videoDir, videoID, &duration, true); err == nil {
		t.Fatal("waveform generation with missing source succeeded")
	}

	for _, path := range preservedPaths {
		assertAssetFixture(t, path, old)
	}
}

func TestForcedPreviewRegenerationPreservesExistingAssetOnCancellation(t *testing.T) {
	videoDir := t.TempDir()
	videoID := "cancelled-video"
	preview := filepath.Join(videoDir, videoID+".preview.mp4")
	old := []byte("prior preview")
	writeAssetFixture(t, preview, old)
	source := filepath.Join(videoDir, "source.mp4")
	writeAssetFixture(t, source, []byte("not a real video"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := generateVideoPreview(ctx, source, videoDir, videoID, true); err == nil {
		t.Fatal("cancelled preview generation succeeded")
	}
	assertAssetFixture(t, preview, old)
}

func TestPublishStagedAssetFilesRetainsUnchangedDirectoryFiles(t *testing.T) {
	root := t.TempDir()
	stagedSeek := filepath.Join(root, "staged-seek")
	targetSeek := filepath.Join(root, "archive", "seek")
	writeAssetFixture(t, filepath.Join(stagedSeek, "levels", "coarse", "seek-000.jpg"), []byte("new generated seek"))
	writeAssetFixture(t, filepath.Join(targetSeek, "levels", "coarse", "seek-000.jpg"), []byte("old generated seek"))
	extra := filepath.Join(targetSeek, "custom", "archived-reference.json")
	writeAssetFixture(t, extra, []byte("preserve this extra file"))

	sources, targets, err := stagedAssetFiles(stagedSeek, targetSeek)
	if err != nil {
		t.Fatal(err)
	}
	if err := publishStagedAssets(context.Background(), sources, targets); err != nil {
		t.Fatalf("publish staged seek files: %v", err)
	}
	assertAssetFixture(t, filepath.Join(targetSeek, "levels", "coarse", "seek-000.jpg"), []byte("new generated seek"))
	assertAssetFixture(t, extra, []byte("preserve this extra file"))
}

func TestPublishStagedAssetsCancellationBeforePublicationPreservesPriorFile(t *testing.T) {
	root := t.TempDir()
	staged := filepath.Join(root, "staged")
	target := filepath.Join(root, "archive", "preview.mp4")
	writeAssetFixture(t, staged, []byte("new preview"))
	writeAssetFixture(t, target, []byte("prior preview"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := publishStagedAssets(ctx, []string{staged}, []string{target})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("publish error = %v, want context.Canceled", err)
	}
	assertAssetFixture(t, target, []byte("prior preview"))
}

func TestPublishStagedAssetsRollsBackEarlierReplacementOnLaterFailure(t *testing.T) {
	root := t.TempDir()
	firstTarget := filepath.Join(root, "archive", "preview.mp4")
	secondTarget := filepath.Join(root, "archive", "waveform")
	directoryExtra := filepath.Join(secondTarget, "keep.json")
	writeAssetFixture(t, firstTarget, []byte("prior preview"))
	writeAssetFixture(t, directoryExtra, []byte("preserve archived directory extra"))
	firstStage := filepath.Join(root, "staged-first")
	secondStage := filepath.Join(root, "staged-second")
	writeAssetFixture(t, firstStage, []byte("replacement preview"))
	writeAssetFixture(t, secondStage, []byte("replacement waveform"))

	err := publishStagedAssets(context.Background(), []string{firstStage, secondStage}, []string{firstTarget, secondTarget})
	if err == nil {
		t.Fatal("publish unexpectedly accepted a directory as a derived asset target")
	}
	assertAssetFixture(t, firstTarget, []byte("prior preview"))
	assertAssetFixture(t, directoryExtra, []byte("preserve archived directory extra"))
}
