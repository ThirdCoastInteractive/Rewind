package ingest

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestHoldAll(t *testing.T) {
	raw := []byte(`{"kinds":["all"],"reason":"maintenance","set_by":"ada","set_at":"2026-10-17T00:00:00Z"}`)
	for _, kind := range []string{"assets", "transcribe", "diarize", "all", "unknown", " Assets "} {
		if !Held(raw, kind) {
			t.Fatalf("Held(%q) = false, want true", kind)
		}
	}
}

func TestHoldAssets(t *testing.T) {
	raw := []byte(`{"kinds":[" assets "]}`)
	if !Held(raw, "assets") || !Held(raw, "ASSETS") {
		t.Fatal("assets hold was not recognized")
	}
	for _, kind := range []string{"transcribe", "diarize", "all", "unknown", ""} {
		if Held(raw, kind) {
			t.Fatalf("Held(%q) = true, want false", kind)
		}
	}
}

func TestHoldEmpty(t *testing.T) {
	samples := [][]byte{
		nil,
		{},
		[]byte("null"),
		[]byte("{}"),
		[]byte(`{"kinds":[]}`),
		[]byte(`{"kinds":null}`),
		[]byte(`{"reason":"no kinds"}`),
		[]byte("{"),
		[]byte(`{"kinds":["nope"]}`),
	}
	for _, raw := range samples {
		if Held(raw, "assets") || Held(raw, "all") || Held(raw, "unknown") {
			t.Fatalf("Held(%q) = true, want false", raw)
		}
	}
}

func TestBuildHoldClear(t *testing.T) {
	prev := []byte(`{"kinds":["assets","transcribe"],"reason":"busy","set_by":"ada","set_at":"2020-01-02T03:04:05Z"}`)

	cleared, err := BuildHold(prev, nil, "", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(cleared, []byte("{}")) || Held(cleared, "assets") || Held(cleared, "transcribe") {
		t.Fatalf("clear with empty kinds = %s", cleared)
	}

	cleared, err = BuildHold(prev, []string{"all"}, "ignored", "bea", true)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(cleared, []byte("{}")) || Held(cleared, "assets") {
		t.Fatalf("clear all = %s", cleared)
	}

	cleared, err = BuildHold(prev, []string{"all", "assets"}, "", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(cleared, []byte("{}")) {
		t.Fatalf("clear containing all = %s", cleared)
	}

	partial, err := BuildHold(prev, []string{"transcribe"}, "", "", true)
	if err != nil {
		t.Fatal(err)
	}
	doc := decodeHold(t, partial)
	if strings.Join(doc.Kinds, ",") != "assets" {
		t.Fatalf("kinds = %#v", doc.Kinds)
	}
	if doc.Reason != "busy" || doc.SetBy != "ada" || doc.SetAt == "" {
		t.Fatalf("partial clear doc = %+v", doc)
	}
	if Held(partial, "transcribe") || !Held(partial, "assets") {
		t.Fatalf("partial clear hold flags failed: %s", partial)
	}

	stillAll, err := BuildHold([]byte(`{"kinds":["all","assets"]}`), []string{"assets"}, "", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if !Held(stillAll, "assets") || !Held(stillAll, "transcribe") {
		t.Fatalf("clearing assets while all remains should keep the hold: %s", stillAll)
	}
}

func TestBuildHoldSet(t *testing.T) {
	freezeHoldClock(t, time.Date(2026, 10, 17, 1, 2, 3, 0, time.UTC))
	next, err := BuildHold([]byte(`{"kinds":["banana","assets"],"reason":"old","set_by":"ada","set_at":"2020-01-02T03:04:05Z"}`), []string{" Assets ", "ASSETS", "Transcribe"}, "later", "bea", false)
	if err != nil {
		t.Fatal(err)
	}
	doc := decodeHold(t, next)
	if strings.Join(doc.Kinds, ",") != "assets,transcribe" {
		t.Fatalf("kinds = %#v", doc.Kinds)
	}
	if doc.Reason != "later" || doc.SetBy != "bea" || doc.SetAt != "2026-10-17T01:02:03Z" {
		t.Fatalf("doc = %+v", doc)
	}
	if !Held(next, "assets") || !Held(next, "transcribe") || Held(next, "diarize") || Held(next, "banana") {
		t.Fatalf("set flags = %s", next)
	}

	fresh, err := BuildHold(nil, []string{"diarize"}, "r", "s", false)
	if err != nil {
		t.Fatal(err)
	}
	if !Held(fresh, "diarize") || Held(fresh, "assets") {
		t.Fatalf("fresh = %s", fresh)
	}
	if _, err := BuildHold([]byte("null"), nil, "", "", false); err == nil || !strings.Contains(err.Error(), "kinds required") {
		t.Fatalf("empty set: %v", err)
	}
	if _, err := BuildHold([]byte("{}"), []string{"nope"}, "", "", false); err == nil || !strings.Contains(err.Error(), `unknown kind "nope"`) {
		t.Fatalf("unknown kind: %v", err)
	}
	if _, err := BuildHold([]byte("{"), []string{"assets"}, "", "", false); err == nil {
		t.Fatal("invalid previous document was accepted")
	}
	emptyClear, err := BuildHold(nil, []string{" "}, "", "", true)
	if err != nil || !bytes.Equal(emptyClear, []byte("{}")) {
		t.Fatalf("clear blank kinds = %s, %v", emptyClear, err)
	}
}

func TestAutomationHoldMigration(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	path := filepath.Join(filepath.Dir(file), "..", "db", "sql", "migrations", "00160_video_automation_hold.sql")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{
		"-- +goose Up",
		"-- +goose Down",
		"ADD COLUMN automation_hold JSONB NOT NULL DEFAULT '{}'",
		"DROP COLUMN IF EXISTS automation_hold",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("migration missing %q", want)
		}
	}
}

func freezeHoldClock(t *testing.T, at time.Time) {
	t.Helper()
	prev := holdClock
	holdClock = func() time.Time { return at }
	t.Cleanup(func() { holdClock = prev })
}

func decodeHold(t *testing.T, raw []byte) holdDoc {
	t.Helper()
	var doc holdDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}
