package ingest

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"thirdcoast.systems/rewind/internal/livedvr"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

func TestMovePublishesArchivePathBeforeHash(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DOWNLOADS_DIR", filepath.Join(root, "downloads"))
	spool := filepath.Join(root, "spool")
	if err := os.MkdirAll(spool, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(spool, "episode.mp4"), []byte("not-a-real-mp4"), 0o644); err != nil {
		t.Fatal(err)
	}
	var placed []string
	videoPath, _, hash, size, err := moveVideoToPermanentStorageWithComparer(context.Background(), "video-id", spool,
		func(context.Context, string, string) (bool, error) { return true, nil },
		func(path string) error {
			placed = append(placed, path)
			if _, statErr := os.Stat(path); statErr != nil {
				t.Fatalf("placed path missing: %v", statErr)
			}
			return nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if videoPath == nil || len(placed) == 0 || placed[0] != *videoPath {
		t.Fatalf("placed %v path %v", placed, videoPath)
	}
	if hash == nil || size == nil || *size != int64(len("not-a-real-mp4")) {
		t.Fatalf("hash %v size %v", hash, size)
	}
}

func TestNestedRecordingRemuxesBeforePublish(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(err)
		}
	}
	root := t.TempDir()
	t.Setenv("DOWNLOADS_DIR", filepath.Join(root, "downloads"))
	spool := filepath.Join(root, "job-id", "recording")
	archive := filepath.Join(downloadsDir(), "video-id")
	for _, dir := range []string{spool, archive} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	preview := filepath.Join(archive, livedvr.Name("video-id", "job-id"))
	partial := filepath.Join(spool, "episode.mp4.part")
	for _, path := range []string{preview, partial} {
		if err := os.WriteFile(path, []byte("retain"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=size=160x90:duration=1", "-c:v", "libx264", "-f", "mpegts", filepath.Join(spool, "episode.mp4"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create transport stream: %v %s", err, out)
	}
	ctx := context.Background()
	published := 0
	_, _, hash, _, err := moveVideoToPermanentStorage(ctx, "video-id", spool, func(path string) error {
		published++
		probe, err := ffmpeg.Probe(ctx, path)
		if err != nil || !ffmpeg.IsStreamableMP4(probe) || !mp4HasFaststart(path) {
			t.Fatalf("published before remux: %v %v", probe, err)
		}
		return nil
	})
	if err != nil || published != 1 || hash == nil {
		t.Fatalf("published=%d hash=%v err=%v", published, hash, err)
	}
	for _, path := range []string{preview, partial} {
		if b, err := os.ReadFile(path); err != nil || string(b) != "retain" {
			t.Fatalf("unexpected change to %s: %v", path, err)
		}
	}
}

func TestPartialReplayIsNotMetadata(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DOWNLOADS_DIR", filepath.Join(root, "downloads"))
	spool := filepath.Join(root, "recording")
	if err := os.MkdirAll(spool, 0755); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"episode.mp4.part", "episode.mp4.part-Frag10", "episode.mp4.ytdl", "episode.info.json"} {
		if err := os.WriteFile(filepath.Join(spool, file), []byte("{}"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	video, _, _, _, err := moveVideoToPermanentStorage(context.Background(), "video-id", spool, nil)
	if err != nil || video != nil {
		t.Fatalf("video=%v err=%v", video, err)
	}
	entries, err := os.ReadDir(filepath.Join(downloadsDir(), "video-id"))
	if err != nil || len(entries) != 1 || entries[0].Name() != "video-id.info.json" {
		t.Fatalf("unexpected archive files: %v %v", entries, err)
	}
}
