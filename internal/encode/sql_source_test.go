package encode

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func exportQueueGateSQLText(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	path := filepath.Join(filepath.Dir(file), "..", "db", "sql", "queries", "hand_internal_encode_stitch.sql")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	needle := "-- source: exportQueueGateSQL"
	at := strings.Index(text, needle)
	if at < 0 {
		t.Fatal("export queue gate SQL was not found")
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
