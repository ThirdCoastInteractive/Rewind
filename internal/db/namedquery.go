package db

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// NamedQuery returns the SQL body for a query name in internal/db/sql/queries.
// The name line and later queries in the same file are omitted.
func NamedQuery(name string) (string, error) {
	if strings.TrimSpace(name) == "" {
		return "", fmt.Errorf("sqlc query name is empty")
	}
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return "", fmt.Errorf("sqlc query directory unavailable")
	}
	dir := filepath.Join(filepath.Dir(file), "sql", "queries")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	marker := "-- name: " + name + " "
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return "", err
		}
		text := string(b)
		i := strings.Index(text, marker)
		if i < 0 {
			continue
		}
		rest := text[i+len(marker):]
		nl := strings.IndexByte(rest, '\n')
		if nl < 0 {
			return "", fmt.Errorf("sqlc query %s has no statement", name)
		}
		body := rest[nl+1:]
		cut := len(body)
		for _, marker := range []string{"\n-- name:", "\n-- source:"} {
			if j := strings.Index(body, marker); j >= 0 && j < cut {
				cut = j
			}
		}
		body = body[:cut]
		body = strings.TrimSpace(body)
		if body == "" {
			return "", fmt.Errorf("sqlc query %s has no statement", name)
		}
		return body, nil
	}
	return "", fmt.Errorf("sqlc query %s not found", name)
}
