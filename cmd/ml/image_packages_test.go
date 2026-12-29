package main

import (
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"testing"
)

// TestMLDockerfileCopiesImportedPackages fails when cmd/ml imports a package
// the ML image does not copy. The image allowlist is what made the align
// worker fail with "no required module provides package .../internal/stitch".
func TestMLDockerfileCopiesImportedPackages(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "ml.Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	copied := map[string]bool{}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "COPY ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 || strings.HasPrefix(fields[1], "--") {
			continue
		}
		src := strings.TrimSuffix(fields[1], "/")
		copied[src] = true
	}
	out, err := exec.Command("go", "list", "-deps", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	const module = "thirdcoast.systems/rewind/"
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, module) {
			continue
		}
		rel := strings.TrimPrefix(line, module)
		if !dockerfileHas(copied, rel) {
			t.Errorf("ml.Dockerfile does not copy %s", rel)
		}
	}
}

func dockerfileHas(copied map[string]bool, rel string) bool {
	for rel != "" && rel != "." {
		if copied[rel] {
			return true
		}
		rel = path.Dir(rel)
	}
	return false
}
