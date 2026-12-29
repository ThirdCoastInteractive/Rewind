package upload_api

import (
	"testing"
	"time"
)

func TestLocalUploadTitleStripsVideoMarker(t *testing.T) {
	got := localUploadTitle("Redbar Radio S21E09 - 2023-10-30 - Red Bar Radio S21 E09.video.mp4")
	want := "Redbar Radio S21E09 - 2023-10-30 - Red Bar Radio S21 E09"
	if got != want {
		t.Fatalf("title %q", got)
	}
	if got := localUploadTitle("episode.mp4"); got != "episode" {
		t.Fatalf("plain title %q", got)
	}
	if got := localUploadTitle("notes.video.mkv"); got != "notes" {
		t.Fatalf("mkv title %q", got)
	}
}

func TestLocalUploadDateUsesFilename(t *testing.T) {
	now := time.Date(2026, 10, 30, 0, 0, 0, 0, time.UTC)
	got := localUploadDate("Redbar Radio S21E09 - 2023-10-30 - Red Bar Radio S21 E09.video.mp4", now)
	if got != "20231030" {
		t.Fatalf("dated file %q", got)
	}
	if got := localUploadDate("episode.mp4", now); got != "20261030" {
		t.Fatalf("undated file %q", got)
	}
	if got := localUploadDate("bad-2023-13-40-tape.mp4", now); got != "20261030" {
		t.Fatalf("invalid date %q", got)
	}
}
