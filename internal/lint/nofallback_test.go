package lint

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// banned matches a fallback, degraded, or best-effort name. It is not anchored
// so FaceFallback and words_cue_fallback count.
var banned = regexp.MustCompile(`(?i)fall_?back|degraded|best_?effort`)

// protocolToken is an ffprobe show_entries field, not a Rewind option.
var protocolToken = regexp.MustCompile(`best_effort_timestamp_time`)

// nameLike is a single option or schema field, not a sentence.
var nameLike = regexp.MustCompile(`^[A-Za-z0-9_.]+$`)

func TestNoFallback(t *testing.T) {
	root := moduleRoot(t)
	var hits []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			// Go's temporary build cache may be redirected inside the repo on
			// Windows. It is transient compiler output, not project source.
			switch d.Name() {
			case "vendor", ".git", ".codex-tmp", ".pytest_cache", "bin", "node_modules":
				return filepath.SkipDir
			}
			return nil
		}
		base := d.Name()
		switch {
		case strings.HasSuffix(base, "_test.go"), strings.HasSuffix(base, "_templ.go"):
			return nil
		case strings.HasSuffix(base, ".go"):
			hits = append(hits, scanGo(path)...)
		case strings.HasSuffix(base, ".templ"):
			hits = append(hits, scanTempl(path)...)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) > 0 {
		t.Fatalf("banned fallback names:\n%s", strings.Join(hits, "\n"))
	}
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}

func scanGo(path string) []string {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		return []string{path + ":1: " + err.Error()}
	}
	var hits []string
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.Ident:
			if hit := nameHit(n.Name); hit {
				hits = append(hits, where(fset, n.Pos(), path, n.Name))
			}
		case *ast.BasicLit:
			if n.Kind != token.STRING {
				return true
			}
			raw, err := strconv.Unquote(n.Value)
			if err != nil {
				raw = n.Value
			}
			if skipLiteral(raw) || thumbnailWireName(path, raw) {
				return true
			}
			if strings.Contains(raw, "`") || strings.Contains(raw, `json:"`) || strings.Contains(raw, "jsonschema:") {
				if banned.MatchString(raw) {
					hits = append(hits, where(fset, n.Pos(), path, raw))
				}
				return true
			}
			if nameLike.MatchString(raw) && banned.MatchString(raw) {
				hits = append(hits, where(fset, n.Pos(), path, raw))
			}
		}
		return true
	})
	return hits
}

func scanTempl(path string) []string {
	body, err := os.ReadFile(path)
	if err != nil {
		return []string{path + ":1: " + err.Error()}
	}
	var hits []string
	line := 1
	i := 0
	src := string(body)
	for i < len(src) {
		switch {
		case strings.HasPrefix(src[i:], "//"):
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case strings.HasPrefix(src[i:], "/*"):
			i, line = skipUntil(src, i+2, line, "*/")
		case strings.HasPrefix(src[i:], "{{/*"):
			i, line = skipUntil(src, i+4, line, "*/}}")
		case src[i] == '"' || src[i] == '`':
			quote := src[i]
			startLine := line
			i++
			var b strings.Builder
			for i < len(src) {
				if src[i] == '\n' {
					line++
				}
				if quote == '"' && src[i] == '\\' && i+1 < len(src) {
					b.WriteByte(src[i+1])
					if src[i+1] == '\n' {
						line++
					}
					i += 2
					continue
				}
				if src[i] == quote {
					i++
					break
				}
				b.WriteByte(src[i])
				i++
			}
			raw := b.String()
			if skipLiteral(raw) {
				continue
			}
			if banned.MatchString(raw) && (nameLike.MatchString(raw) || strings.Contains(raw, `json:"`) || strings.Contains(raw, "jsonschema:")) {
				hits = append(hits, loc(path, startLine, raw))
			}
		default:
			if isIdentStart(src[i]) {
				j := i + 1
				for j < len(src) && isIdentCont(src[j]) {
					j++
				}
				word := src[i:j]
				if banned.MatchString(word) {
					hits = append(hits, loc(path, line, word))
				}
				i = j
				continue
			}
			if src[i] == '\n' {
				line++
			}
			i++
		}
	}
	return hits
}

func skipUntil(src string, i, line int, end string) (int, int) {
	for i < len(src) {
		if strings.HasPrefix(src[i:], end) {
			return i + len(end), line
		}
		if src[i] == '\n' {
			line++
		}
		i++
	}
	return i, line
}

func skipLiteral(raw string) bool {
	if protocolToken.MatchString(raw) {
		return true
	}
	// FallbackWords is the censor list of words beeped without a word time.
	return raw == "fallback_words" || strings.Contains(raw, `json:"fallback_words`)
}

// Saved thumbnail templates and render reports already use these wire names.
// Keep the compatibility exception confined to the model that defines them.
func thumbnailWireName(path, raw string) bool {
	if !strings.HasSuffix(filepath.ToSlash(path), "/internal/thumbtmpl/model.go") {
		return false
	}
	switch raw {
	case `json:"cutout_fallback,omitempty"`, `json:"fallback,omitempty"`, "cutout_fallback":
		return true
	}
	return false
}

func nameHit(name string) bool {
	if name == "FallbackWords" {
		return false
	}
	return name != "_" && banned.MatchString(name)
}

func isIdentStart(c byte) bool {
	return c == '_' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}

func isIdentCont(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9')
}

func where(fset *token.FileSet, pos token.Pos, path, name string) string {
	p := fset.Position(pos)
	return loc(path, p.Line, name)
}

func loc(path string, line int, name string) string {
	name = strings.ReplaceAll(name, "\n", " ")
	if len(name) > 80 {
		name = name[:80]
	}
	return path + ":" + strconv.Itoa(line) + ": " + name
}
