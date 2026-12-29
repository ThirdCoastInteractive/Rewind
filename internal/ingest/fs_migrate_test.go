package ingest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMoveVideoToPermanentStorageProtectsExistingMP4(t *testing.T) {
	tests := []struct {
		name                          string
		oldDuration, incomingDuration float64
		wantIncoming                  bool
		compareError                  bool
	}{
		{name: "shorter live capture", oldDuration: 10, incomingDuration: 2, wantIncoming: false},
		{name: "longer capture", oldDuration: 10, incomingDuration: 12, wantIncoming: true},
		{name: "unknown duration comparison", oldDuration: 10, incomingDuration: 12, wantIncoming: false, compareError: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("DOWNLOADS_DIR", filepath.Join(root, "downloads"))
			spool := filepath.Join(root, "spool")
			if err := os.MkdirAll(spool, 0o755); err != nil {
				t.Fatal(err)
			}
			master := filepath.Join(root, "downloads", "video-id", "video-id.video.mp4")
			if err := os.MkdirAll(filepath.Dir(master), 0o755); err != nil {
				t.Fatal(err)
			}
			oldBytes := make([]byte, 2048)
			copy(oldBytes, "archived-master")
			candidateBytes := make([]byte, 2048)
			copy(candidateBytes, "incoming-capture")
			if err := os.WriteFile(master, oldBytes, 0o644); err != nil {
				t.Fatal(err)
			}
			archiveReceipt := filepath.Join(filepath.Dir(master), "video-id.segment-capture.json")
			candidateReceipt := filepath.Join(spool, "rewind-segment-capture.receipt")
			if err := os.WriteFile(archiveReceipt, []byte("archived-receipt"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(candidateReceipt, []byte("incoming-receipt"), 0o600); err != nil {
				t.Fatal(err)
			}
			candidate := filepath.Join(spool, "z-capture.mp4")
			if err := os.WriteFile(candidate, candidateBytes, 0o644); err != nil {
				t.Fatal(err)
			}

			compare := func(_ context.Context, existingPath, candidatePath string) (bool, error) {
				old, err := os.ReadFile(existingPath)
				if err != nil {
					return false, err
				}
				incoming, err := os.ReadFile(candidatePath)
				if err != nil {
					return false, err
				}
				if string(old[:15]) != "archived-master" || string(incoming[:16]) != "incoming-capture" {
					t.Fatalf("comparison saw unexpected files")
				}
				if tc.compareError {
					return false, os.ErrInvalid
				}
				return tc.incomingDuration >= tc.oldDuration, nil
			}
			videoPath, _, _, _, err := moveVideoToPermanentStorageWithComparer(context.Background(), "video-id", spool, compare, nil)
			if err != nil {
				t.Fatal(err)
			}
			if videoPath == nil || *videoPath != master {
				t.Fatalf("video path=%v want %q", videoPath, master)
			}
			got, err := os.ReadFile(master)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantIncoming && string(got[:16]) != "incoming-capture" {
				t.Fatal("longer candidate was not published")
			}
			if !tc.wantIncoming && string(got[:15]) != "archived-master" {
				t.Fatal("shorter candidate replaced archived master")
			}
			wantReceipt := "archived-receipt"
			if tc.wantIncoming {
				wantReceipt = "incoming-receipt"
			} else if got, err := os.ReadFile(candidateReceipt); err != nil || string(got) != "incoming-receipt" {
				t.Fatalf("discarded rejected capture receipt %q, %v", got, err)
			}
			if got, err := os.ReadFile(archiveReceipt); err != nil || string(got) != wantReceipt {
				t.Fatalf("wrong published recovery receipt %q, %v", got, err)
			}
			if _, err := os.Stat(candidate); tc.wantIncoming && !os.IsNotExist(err) {
				t.Fatalf("accepted candidate source still exists: %v", err)
			} else if !tc.wantIncoming && err != nil {
				t.Fatalf("rejected source was not retained: %v", err)
			}
		})
	}
}

func TestNormalizedMKVCandidateKeepsLongerMP4AndSource(t *testing.T) {
	for _, tc := range []struct {
		name    string
		compare archiveComparer
	}{
		{name: "shorter output", compare: func(context.Context, string, string) (bool, error) { return false, nil }},
		{name: "duration probe failed", compare: func(context.Context, string, string) (bool, error) { return false, os.ErrInvalid }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			master := filepath.Join(dir, "video-id.video.mp4")
			source := filepath.Join(dir, "video-id.video.mkv")
			candidate := filepath.Join(dir, ".normalized.mp4")
			for path, body := range map[string]string{
				master:    "archived-master",
				source:    "original-mkv",
				candidate: "short-output",
			} {
				if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			published, err := publishNormalizedCandidate(context.Background(), source, candidate, master, tc.compare)
			if err != nil {
				t.Fatal(err)
			}
			if published {
				t.Fatal("shorter or unverifiable normalized output was published")
			}
			for path, want := range map[string]string{master: "archived-master", source: "original-mkv"} {
				got, err := os.ReadFile(path)
				if err != nil || string(got) != want {
					t.Fatalf("%s bytes=%q err=%v want %q", path, got, err, want)
				}
			}
		})
	}
}

func TestArchiveDurationAllowsReplacement(t *testing.T) {
	tests := []struct {
		name                string
		existing, candidate float64
		want                bool
	}{
		{name: "longer candidate", existing: 10, candidate: 12, want: true},
		{name: "equal duration", existing: 10, candidate: 10, want: true},
		{name: "shorter candidate", existing: 12, candidate: 10, want: false},
		{name: "unknown existing", candidate: 10, want: false},
		{name: "unknown candidate", existing: 10, want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := archiveDurationAllowsReplacement(tc.existing, tc.candidate); got != tc.want {
				t.Fatalf("archiveDurationAllowsReplacement(%v, %v)=%v want %v", tc.existing, tc.candidate, got, tc.want)
			}
		})
	}
}

func TestMigrateLeavesAbsentPathAlone(t *testing.T) {
	const key = "org/tenant/uid/uid.video.mp4"
	got, thumb, err := migrateVideoAssetsToCanonicalDir(t.Context(), "vid", key, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got != key || thumb != nil {
		t.Fatalf("got %q thumb %#v", got, thumb)
	}
}

func TestStageFileCopyNeverTruncatesPublishedMaster(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "published.video.mp4")
	if err := os.WriteFile(dst, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := stageFileCopy(strings.NewReader("half"), dst, 0o600, 8); err == nil {
		t.Fatal("accepted a truncated copy")
	}
	if got, err := os.ReadFile(dst); err != nil || string(got) != "original" {
		t.Fatalf("lost original during failed copy: %q %v", got, err)
	}
	if err := stageFileCopy(strings.NewReader("complete"), dst, 0o600, 8); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(dst); err != nil || string(got) != "complete" {
		t.Fatalf("failed to publish complete copy: %q %v", got, err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
		t.Fatalf("staging artifacts left: %v %v", files, err)
	}
}
