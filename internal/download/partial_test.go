package download

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFinishPartialMigrationUpIsIdempotent(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "db", "sql", "migrations", "00119_download_finish_partial.sql"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	up, _, ok := strings.Cut(text, "-- +goose Down")
	if !ok || !strings.Contains(up, "-- +goose Up") {
		t.Fatal("migration is missing goose up/down sections")
	}
	if !strings.Contains(up, "ADD COLUMN IF NOT EXISTS finish_partial") {
		t.Fatalf("finish_partial up migration is not idempotent:\n%s", up)
	}
}

func TestSalvagePartialCapturePromotesPart(t *testing.T) {
	dir := t.TempDir()
	part := filepath.Join(dir, "kick_live.mp4.part")
	if err := os.WriteFile(part, bytes.Repeat([]byte("x"), 2048), 0o644); err != nil {
		t.Fatal(err)
	}
	info := filepath.Join(dir, "kick_live.info.json")
	if err := os.WriteFile(info, []byte(`{"id":"1","is_live":true}`), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := salvagePartialCapture(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "kick_live.mp4")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(part); !os.IsNotExist(err) {
		t.Fatalf("part file still present: %v", err)
	}
	if _, err := os.Stat(info); err != nil {
		t.Fatal(err)
	}
}

func TestSalvageKeepsLargerCaptureOverShortRemux(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "clip.mp4"), bytes.Repeat([]byte("a"), 2048), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "clip.ts.part"), bytes.Repeat([]byte("b"), 8192), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := salvagePartialCapture(dir); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "clip.ts"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 8192 {
		t.Fatalf("promoted capture length = %d", len(got))
	}
	if _, err := os.Stat(filepath.Join(dir, "clip.mp4")); !os.IsNotExist(err) {
		t.Fatal("short mp4 should have been set aside")
	}
	if _, err := os.Stat(filepath.Join(dir, "clip.mp4.aside")); err != nil {
		t.Fatal(err)
	}
}

func TestSalvagePartialCaptureRejectsEmpty(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "clip.mp4.part"), []byte("no"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := salvagePartialCapture(dir); err == nil {
		t.Fatal("expected an error for a tiny partial")
	}
}

func TestPatchInfoDurationPreservesLiveIdentity(t *testing.T) {
	raw := []byte(`{"id":"131801330","is_live":true,"live_status":"is_live","view_count":9007199254740993,"duration":null,"title":"a < b & c"}`)
	patched, err := patchInfoDuration(raw, 7261.5)
	if err != nil {
		t.Fatal(err)
	}
	text := string(patched)
	if !strings.Contains(text, `"view_count":9007199254740993`) {
		t.Fatalf("view count was rewritten: %s", text)
	}
	if !strings.Contains(text, `"is_live":true`) || !strings.Contains(text, `"live_status":"is_live"`) {
		t.Fatalf("live identity changed: %s", text)
	}
	if !strings.Contains(text, `a < b & c`) {
		t.Fatalf("title was escaped: %s", text)
	}
	var doc map[string]any
	if err := json.Unmarshal(patched, &doc); err != nil {
		t.Fatal(err)
	}
	dur, ok := doc["duration"].(float64)
	if !ok || dur != 7261.5 {
		t.Fatalf("duration = %#v", doc["duration"])
	}
}
