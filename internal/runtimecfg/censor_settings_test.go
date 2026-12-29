package runtimecfg

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCensorSettingsDropFallbackAndPadDefault(t *testing.T) {
	for _, d := range Registry {
		if d.Key == "censor.fallback" {
			t.Fatalf("censor.fallback still in the catalog: %+v", d)
		}
	}
	if _, ok := Defaults()["censor.fallback"]; ok {
		t.Fatal("defaults include censor.fallback")
	}
	if err := Validate("censor.fallback", "cue"); err == nil {
		t.Fatal("Validate accepted removed censor.fallback")
	}
	if got := Defaults()["censor.pad_ms"]; got != 50 {
		t.Fatalf("censor.pad_ms=%v (%T) want 50", got, got)
	}
	if err := Validate("censor.pad_ms", 50); err != nil {
		t.Fatal(err)
	}
}

func TestCensorFallbackMigrationDeletesOnlyThatKey(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "db", "sql", "migrations", "00164_drop_censor_fallback.sql"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	const stmt = "DELETE FROM runtime_settings WHERE key = 'censor.fallback';"
	if strings.Count(text, stmt) != 1 {
		t.Fatalf("want one delete of censor.fallback, file:\n%s", text)
	}
	upper := strings.ToUpper(text)
	if strings.Contains(upper, "TRUNCATE") || strings.Contains(upper, "UPDATE RUNTIME_SETTINGS") || strings.Contains(upper, "DELETE FROM RUNTIME_SETTINGS;") {
		t.Fatal("migration changes more than the censor.fallback row")
	}
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(strings.TrimRight(line, "\r"))
		if trimmed == "" || strings.HasPrefix(trimmed, "--") {
			continue
		}
		if strings.Contains(strings.ToUpper(trimmed), "DELETE") && trimmed != stmt {
			t.Fatalf("unexpected delete: %s", trimmed)
		}
	}
	for _, key := range []string{"censor.enabled", "censor.mode", "censor.pad_ms", "censor.mild", "censor.mask", "censor.extra", "censor.allow", "censor.tone_hz", "censor.clip"} {
		if strings.Contains(text, key) {
			t.Fatalf("migration mentions %s", key)
		}
	}
}
