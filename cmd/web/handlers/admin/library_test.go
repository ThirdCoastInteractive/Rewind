package admin

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestPlanCold(t *testing.T) {
	now := time.Date(2026, 4, 10, 15, 0, 0, 0, time.UTC)
	plan, err := planCold(json.RawMessage(`"90"`), json.RawMessage(`"1"`), now)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Days != 90 || plan.MinBytes != 1024*1024*1024 {
		t.Fatalf("plan %+v", plan)
	}
	if !plan.Cutoff.Equal(now.AddDate(0, 0, -90)) {
		t.Fatalf("cutoff %s", plan.Cutoff)
	}
	gb, err := planCold(json.RawMessage(`1`), json.RawMessage(`1.5`), now)
	if err != nil {
		t.Fatal(err)
	}
	wantBytes := int64(math.Round(1.5 * 1024 * 1024 * 1024))
	if gb.Days != 1 || gb.MinBytes != wantBytes {
		t.Fatalf("fractional %+v", gb)
	}
	for _, raw := range []string{`0`, `"-1"`, `"3651"`, `"1.5"`, `""`, `"nope"`} {
		if _, err := planCold(json.RawMessage(raw), json.RawMessage(`1`), now); err == nil {
			t.Fatalf("days %s accepted", raw)
		}
	}
	for _, raw := range []string{`0`, `"-1"`, `"4097"`, `""`} {
		if _, err := planCold(json.RawMessage(`90`), json.RawMessage(raw), now); err == nil {
			t.Fatalf("size %s accepted", raw)
		}
	}
}

func TestColdActivity(t *testing.T) {
	cutoff := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if coldEligible(cutoff.Add(time.Hour), cutoff.Add(-24*time.Hour), cutoff) {
		t.Fatal("played after the cutoff")
	}
	if !coldEligible(cutoff.Add(-time.Hour), time.Now(), cutoff) {
		t.Fatal("played long ago")
	}
	if coldEligible(time.Time{}, cutoff.Add(time.Hour), cutoff) {
		t.Fatal("never played, saved after the cutoff")
	}
	if !coldEligible(time.Time{}, cutoff.Add(-time.Hour), cutoff) {
		t.Fatal("never played, saved before the cutoff")
	}
	if !coldEligible(cutoff, cutoff.Add(time.Hour), cutoff) {
		t.Fatal("played at the cutoff")
	}
}

func TestColdIDsForRelease(t *testing.T) {
	a, b, c := pgtype.UUID{}, pgtype.UUID{}, pgtype.UUID{}
	_ = a.Scan("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	_ = b.Scan("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb")
	_ = c.Scan("cccccccc-cccc-cccc-cccc-cccccccccccc")
	eligible := []pgtype.UUID{a, b, c}

	work, skipped := coldUUIDsForRelease(eligible, []string{"BBBBBBBB-BBBB-BBBB-BBBB-BBBBBBBBBBBB", "nope"}, "selected")
	if skipped != 1 || len(work) != 1 || work[0] != b {
		t.Fatalf("selected work=%v skipped=%d", work, skipped)
	}
	work, skipped = coldUUIDsForRelease(eligible, []string{"aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"}, "selected")
	if skipped != 0 || len(work) != 1 {
		t.Fatalf("duplicate work=%v skipped=%d", work, skipped)
	}
	work, skipped = coldUUIDsForRelease(eligible, []string{"nope"}, "all")
	if skipped != 0 || len(work) != 3 {
		t.Fatalf("all work=%d skipped=%d", len(work), skipped)
	}
	work, skipped = coldUUIDsForRelease(eligible, []string{"aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"}, "")
	if len(work) != 1 || skipped != 0 {
		t.Fatal("blank mode must not release the full set")
	}
}

func TestColdMediaSQLKeepsProtected(t *testing.T) {
	// go test runs in the package source directory. Avoid compiled-in host
	// paths so this source guard also works with cross-compiled test runners.
	path := filepath.Join("..", "..", "..", "..", "internal", "db", "sql", "queries", "storage_queries.sql")
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	if strings.Contains(strings.ToUpper(text), "DELETE FROM") {
		t.Fatal("cold media SQL deletes rows")
	}
	parts := map[string]string{}
	for _, chunk := range strings.Split(text, "-- name: ") {
		line, rest, found := strings.Cut(chunk, "\n")
		if !found {
			continue
		}
		name := strings.TrimSpace(strings.Split(line, " ")[0])
		parts[name] = rest
	}
	for _, name := range []string{"CountColdMedia", "ListColdMedia", "ListColdMediaIDs"} {
		q := parts[name]
		if q == "" {
			t.Fatalf("missing %s", name)
		}
		for _, needle := range []string{"v.protected", "c.protected", "COALESCE", "MAX(p.updated_at)", "v.created_at"} {
			if !strings.Contains(q, needle) {
				t.Fatalf("%s missing %s", name, needle)
			}
		}
	}
	for _, name := range []string{"ListColdMedia", "ListColdMediaIDs"} {
		if !strings.Contains(parts[name], "NOT v.protected") {
			t.Fatalf("%s keeps protected videos", name)
		}
	}
	rel := parts["ReleaseVideoMedia"]
	if !strings.Contains(rel, "media = 'metadata'") || !strings.Contains(rel, "AND media = 'file'") {
		t.Fatalf("release SQL: %s", rel)
	}
}
