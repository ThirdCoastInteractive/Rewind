package exportq

import (
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/db"
)

func mustNamedQuery(t *testing.T, name string) string {
	t.Helper()
	sql, err := db.NamedQuery(name)
	if err != nil {
		t.Fatal(err)
	}
	return sql
}

func TestLiveSQLDoesNotReadDocuments(t *testing.T) {
	banned := []string{"document_snapshot", "stitch_export_is_short", "jsonb_array_elements"}
	for _, sql := range []struct {
		name string
		text string
	}{
		{"liveCountSQL", liveCountSQL},
		{"liveProgressSQL", mustNamedQuery(t, "LiveProgress")},
		{"liveWindowSQL", liveWindowSQL},
	} {
		for _, needle := range banned {
			if i := strings.Index(sql.text, needle); i >= 0 {
				start := i - 40
				if start < 0 {
					start = 0
				}
				end := i + len(needle) + 40
				if end > len(sql.text) {
					end = len(sql.text)
				}
				t.Errorf("%s contains %s: %q", sql.name, needle, sql.text[start:end])
			}
		}
	}
}
