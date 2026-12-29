package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckClassifiesStaticSQL(t *testing.T) {
	root := t.TempDir()
	writeLintGo(t, root, "pkg/query.go", `package pkg

func allowed(ctx context.Context, db execer, where string) {
	db.Exec(ctx, "SET LOCAL jit=off")
	db.Exec(ctx, "SELECT pg_notify('channel', 'payload')")
	db.Exec(ctx, "SELECT pg_advisory_lock(1)")
	db.Query(ctx, "SELECT set_config('enable_bitmapscan', 'off', true)")
	// sqlc-ok: the order column is chosen from a fixed allowlist
	db.Query(ctx, "SELECT id FROM widgets ORDER BY name")
	db.Query(ctx, "SELECT id FROM widgets WHERE " + where)
}

func rejected(ctx context.Context, db execer) {
	db.Query(ctx, "SELECT id FROM widgets")
	// sqlc-ok:
	db.Query(ctx, "DELETE FROM widgets WHERE id = $1")
}

type execer interface{}
`)
	findings, err := Check(root)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, finding := range findings {
		got = append(got, finding.Message)
	}
	text := strings.Join(got, "\n")
	if !strings.Contains(text, "SELECT id FROM widgets") || !strings.Contains(text, "DELETE FROM widgets") {
		t.Fatalf("expected the two static statements, got %s", text)
	}
	for _, absent := range []string{"SET LOCAL", "pg_notify", "pg_advisory", "set_config", "ORDER BY name"} {
		if strings.Contains(text, absent) {
			t.Fatalf("classified %s as static SQL: %s", absent, text)
		}
	}
	if len(findings) != 2 {
		t.Fatalf("got %d findings: %s", len(findings), text)
	}
}

func TestCheckBaselineRejectsStaleAndNewSQL(t *testing.T) {
	root := t.TempDir()
	path := "pkg/query.go"
	writeLintGo(t, root, path, `package pkg

func q(ctx context.Context, db execer) {
	db.Query(ctx, "SELECT id FROM kept")
}

type execer interface{}
`)
	found, err := Collect(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteBaseline(root, found); err != nil {
		t.Fatal(err)
	}
	if findings, err := Check(root); err != nil || len(findings) != 0 {
		t.Fatalf("baseline should match current SQL: %v %v", err, findings)
	}
	writeLintGo(t, root, path, `package pkg

func q(ctx context.Context, db execer) {
	db.Query(ctx, "SELECT id FROM replacement")
}

type execer interface{}
`)
	findings, err := Check(root)
	if err != nil {
		t.Fatal(err)
	}
	var stale, fresh bool
	for _, finding := range findings {
		if strings.Contains(finding.Message, "no longer matches") {
			stale = true
		}
		if strings.Contains(finding.Message, "SELECT id FROM replacement") {
			fresh = true
		}
	}
	if !stale || !fresh {
		t.Fatalf("expected a stale baseline entry and the new query, got %#v", findings)
	}
}

func TestCheckSkipsLocalScratchDirectories(t *testing.T) {
	root := t.TempDir()
	source := `package scratch
func query(ctx context.Context, db execer) { db.Query(ctx, "SELECT id FROM widgets") }
type execer interface{}
`
	for _, dir := range []string{".cache", ".codex-tmp", "bin"} {
		writeLintGo(t, root, dir+"/scratch/query.go", source)
	}
	writeLintGo(t, root, "internal/production/query.go", source)
	findings, err := Check(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].Path != "internal/production/query.go" {
		t.Fatalf("expected only production SQL, got %#v", findings)
	}
}

func writeLintGo(t *testing.T, root, rel, source string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
}
