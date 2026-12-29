package storage

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
)

func TestClassifyVideoFilesSplitsSourceAndGenerated(t *testing.T) {
	id := uuid.NewString()
	root := t.TempDir()
	dir := filepath.Join(root, id)
	for _, rel := range []string{
		id + ".video.mp4",
		id + ".info.json",
		id + ".src_thumbnail.jpg",
		id + ".segment-capture.json",
		filepath.Join("streams", "index.m3u8"),
		id + ".thumbnail.jpg",
		id + ".thumbnail.md.jpg",
		id + ".preview.mp4",
		filepath.Join("waveform", "peaks.i16"),
		filepath.Join("seek", "seek.json"),
		filepath.Join(".seek-work", "frame.jpg"),
		id + ".captions.en.vtt",
		id + ".whisper.wav",
		".rewind-audio-16k.wav",
	} {
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	sourcePath := filepath.Join(dir, id+".video.mp4")
	split, err := ClassifyVideoFiles(root, id, sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(split.Source) != 5 || split.SourceBytes != 5 {
		t.Fatalf("source files = %d bytes %d, want 5 files", len(split.Source), split.SourceBytes)
	}
	if len(split.Generated) != 9 || split.GeneratedBytes != 9 {
		t.Fatalf("generated files = %d bytes %d, want 9 files", len(split.Generated), split.GeneratedBytes)
	}
	clearSource, clearGenerated := manifestClears(id, sourcePath, []string{id + ".video.mp4", filepath.Join("seek", "seek.json")})
	if !clearSource || !clearGenerated {
		t.Fatalf("manifest flags source=%v generated=%v", clearSource, clearGenerated)
	}
	clearSource, clearGenerated = manifestClears(id, sourcePath, []string{id + ".preview.mp4"})
	if clearSource || !clearGenerated {
		t.Fatalf("generated-only flags source=%v generated=%v", clearSource, clearGenerated)
	}
}
