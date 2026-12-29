package mcp

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// movedQuery returns the sqlc statement marked "-- source: name" in the hand MCP query files.
// Those statements used to be Go constants in this package. The tests still check the text
// that production executes.
func movedQuery(t *testing.T, name string) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	dir := filepath.Join(filepath.Dir(file), "..", "db", "sql", "queries")
	paths, err := filepath.Glob(filepath.Join(dir, "hand_internal_mcp_*.sql"))
	if err != nil {
		t.Fatal(err)
	}
	needle := "-- source: " + name
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		at := strings.Index(text, needle)
		if at < 0 {
			continue
		}
		rest := text[at+len(needle):]
		if nl := strings.Index(rest, "\n"); nl >= 0 {
			rest = rest[nl+1:]
		}
		if strings.HasPrefix(rest, "-- name:") {
			if nl := strings.Index(rest, "\n"); nl >= 0 {
				rest = rest[nl+1:]
			}
		}
		if next := strings.Index(rest, "\n-- source:"); next >= 0 {
			rest = rest[:next]
		}
		return strings.TrimSpace(rest)
	}
	t.Fatalf("moved query %s not found", name)
	return ""
}
