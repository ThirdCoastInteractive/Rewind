package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"hash/fnv"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Finding is one static SQL call that is not in the baseline and has no reason.
type Finding struct {
	Path    string
	Line    int
	Message string
	Key     string
	SQL     string
}

// Collect returns every static SQL call, including calls already in the baseline.
func Collect(root string) ([]Finding, error) {
	seen := map[string]Finding{}
	var ordered []Finding
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return skipDir(root, path, entry.Name())
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || !entry.IsDir() {
			return walkErr
		}
		if err := skipDir(root, path, entry.Name()); err != nil {
			return err
		}
		findings, err := checkDir(root, path)
		if err != nil {
			return err
		}
		for _, finding := range findings {
			if _, ok := seen[finding.Key]; ok {
				continue
			}
			seen[finding.Key] = finding
			ordered = append(ordered, finding)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return ordered, nil
}

// Check walks production Go under root. Findings are new static SQL calls and
// baseline entries that no longer match a call.
func Check(root string) ([]Finding, error) {
	ordered, err := Collect(root)
	if err != nil {
		return nil, err
	}
	baseline, err := readBaseline(filepath.Join(root, "cmd", "lint-sqlc", "baseline.txt"))
	if err != nil {
		return nil, err
	}
	var out []Finding
	for _, finding := range ordered {
		if _, ok := baseline[finding.Key]; ok {
			delete(baseline, finding.Key)
			continue
		}
		out = append(out, finding)
	}
	var stale []string
	for key := range baseline {
		stale = append(stale, key)
	}
	sort.Strings(stale)
	for _, key := range stale {
		path, _, _ := strings.Cut(key, "\t")
		_, hash, _ := strings.Cut(key, "\t")
		out = append(out, Finding{Path: path, Line: 1, Message: "baseline entry no longer matches a static SQL call (" + hash + ")", Key: key})
	}
	return out, nil
}

// WriteBaseline records the static SQL calls currently present.
func WriteBaseline(root string, findings []Finding) error {
	keys := make([]string, 0, len(findings))
	for _, finding := range findings {
		if finding.Key == "" {
			continue
		}
		keys = append(keys, finding.Key)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("# Pre-existing static SQL. New calls fail until they move to sqlc or carry a sqlc-ok reason.\n")
	for _, key := range keys {
		b.WriteString(key)
		b.WriteByte('\n')
	}
	path := filepath.Join(root, "cmd", "lint-sqlc", "baseline.txt")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

func skipDir(root, path, name string) error {
	if path != root && (name == "vendor" || name == ".git" || name == ".cache" || name == ".codex-tmp" || name == "node_modules" || name == "bin" || name == "testdata") {
		return filepath.SkipDir
	}
	return nil
}

func checkDir(root, dir string) ([]Finding, error) {
	if !hasProductionGo(dir) {
		return nil, nil
	}
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, dir, func(info os.FileInfo) bool {
		name := info.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || strings.HasSuffix(name, "_gen.go") || strings.HasSuffix(name, "_templ.go") {
			return false
		}
		return true
	}, 0)
	if err != nil {
		return nil, err
	}
	var findings []Finding
	for _, pkg := range pkgs {
		consts := constStrings(pkg)
		for _, file := range pkg.Files {
			rel, err := filepath.Rel(root, fset.File(file.Pos()).Name())
			if err != nil {
				return nil, err
			}
			rel = filepath.ToSlash(rel)
			src, err := os.ReadFile(fset.File(file.Pos()).Name())
			if err != nil {
				return nil, err
			}
			lines := strings.Split(string(src), "\n")
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok {
					continue
				}
				locals := localStrings(fn, consts)
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					call, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}
					arg := sqlArgument(call)
					if arg == nil {
						return true
					}
					text, ok := resolveString(arg, locals)
					if !ok {
						return true
					}
					if !staticSQL(text) || excused(lines, fset.Position(call.Pos()).Line) {
						return true
					}
					norm := normalizeSQL(text)
					key := rel + "\t" + hashSQL(norm)
					preview := norm
					if len(preview) > 80 {
						preview = preview[:80]
					}
					findings = append(findings, Finding{
						Path:    rel,
						Line:    fset.Position(call.Pos()).Line,
						Message: "static SQL in Go; move it to sqlc or add a sqlc-ok reason (" + preview + ")",
						Key:     key,
						SQL:     norm,
					})
					return true
				})
			}
		}
	}
	return findings, nil
}

func hasProductionGo(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || strings.HasSuffix(name, "_gen.go") || strings.HasSuffix(name, "_templ.go") {
			continue
		}
		return true
	}
	return false
}

func sqlArgument(call *ast.CallExpr) ast.Expr {
	name := funcName(call.Fun)
	switch name {
	case "QueryContext", "QueryRowContext", "ExecContext":
		if len(call.Args) >= 2 {
			return call.Args[1]
		}
	case "Query", "QueryRow", "Exec":
		if len(call.Args) == 0 {
			return nil
		}
		if isContextExpr(call.Args[0]) {
			if len(call.Args) >= 2 {
				return call.Args[1]
			}
			return nil
		}
		return call.Args[0]
	default:
		return nil
	}
	return nil
}

func funcName(expr ast.Expr) string {
	switch f := expr.(type) {
	case *ast.Ident:
		return f.Name
	case *ast.SelectorExpr:
		return f.Sel.Name
	case *ast.IndexExpr:
		return funcName(f.X)
	case *ast.ParenExpr:
		return funcName(f.X)
	default:
		return ""
	}
}

func isContextExpr(expr ast.Expr) bool {
	switch v := expr.(type) {
	case *ast.Ident:
		return v.Name == "ctx" || strings.HasSuffix(v.Name, "Ctx")
	case *ast.CallExpr:
		sel, ok := v.Fun.(*ast.SelectorExpr)
		return ok && sel.Sel.Name == "Context"
	case *ast.SelectorExpr:
		return v.Sel.Name == "Context"
	default:
		return false
	}
}

func constStrings(pkg *ast.Package) map[string]string {
	known := map[string]string{}
	for pass := 0; pass < 4; pass++ {
		for _, file := range pkg.Files {
			for _, decl := range file.Decls {
				group, ok := decl.(*ast.GenDecl)
				if !ok || group.Tok != token.CONST {
					continue
				}
				for _, spec := range group.Specs {
					value, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for i, name := range value.Names {
						if i >= len(value.Values) {
							continue
						}
						if text, ok := resolveString(value.Values[i], known); ok {
							known[name.Name] = text
						}
					}
				}
			}
		}
	}
	return known
}

func localStrings(fn *ast.FuncDecl, consts map[string]string) map[string]string {
	known := make(map[string]string, len(consts)+4)
	for key, value := range consts {
		known[key] = value
	}
	if fn == nil || fn.Body == nil {
		return known
	}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		assign, ok := n.(*ast.AssignStmt)
		if !ok || len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
			return true
		}
		name, ok := assign.Lhs[0].(*ast.Ident)
		if !ok {
			return true
		}
		if text, ok := resolveString(assign.Rhs[0], known); ok {
			known[name.Name] = text
		}
		return true
	})
	return known
}

func resolveString(expr ast.Expr, known map[string]string) (string, bool) {
	switch v := expr.(type) {
	case *ast.BasicLit:
		if v.Kind != token.STRING {
			return "", false
		}
		text, err := strconv.Unquote(v.Value)
		return text, err == nil
	case *ast.Ident:
		text, ok := known[v.Name]
		return text, ok
	case *ast.ParenExpr:
		return resolveString(v.X, known)
	case *ast.BinaryExpr:
		if v.Op != token.ADD {
			return "", false
		}
		left, okL := resolveString(v.X, known)
		right, okR := resolveString(v.Y, known)
		return left + right, okL && okR
	default:
		return "", false
	}
}

func staticSQL(text string) bool {
	norm := normalizeSQL(text)
	if norm == "" {
		return false
	}
	verb := strings.ToUpper(strings.Fields(norm)[0])
	switch verb {
	case "SET", "RESET", "LOCK", "LISTEN", "UNLISTEN", "NOTIFY", "SHOW", "BEGIN", "COMMIT", "ROLLBACK", "SAVEPOINT", "RELEASE", "DISCARD", "VACUUM", "ANALYZE", "EXPLAIN", "LOAD", "CHECKPOINT", "CLUSTER", "REINDEX", "TRUNCATE":
		return false
	}
	upper := strings.ToUpper(norm)
	if strings.Contains(upper, "PG_NOTIFY") || strings.Contains(upper, "PG_ADVISORY") || strings.Contains(upper, "SET_CONFIG(") {
		return false
	}
	switch verb {
	case "SELECT", "INSERT", "UPDATE", "DELETE", "WITH":
		return true
	default:
		return false
	}
}

func normalizeSQL(text string) string {
	var b strings.Builder
	inLine, inBlock := false, false
	var quote byte
	for i := 0; i < len(text); i++ {
		c := text[i]
		if inLine {
			if c == '\n' {
				inLine = false
				b.WriteByte('\n')
			}
			continue
		}
		if inBlock {
			if c == '*' && i+1 < len(text) && text[i+1] == '/' {
				inBlock = false
				i++
			}
			continue
		}
		if quote != 0 {
			b.WriteByte(c)
			if c == quote && (i == 0 || text[i-1] != '\\') {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			b.WriteByte(c)
			continue
		}
		if c == '-' && i+1 < len(text) && text[i+1] == '-' {
			inLine = true
			i++
			continue
		}
		if c == '/' && i+1 < len(text) && text[i+1] == '*' {
			inBlock = true
			i++
			continue
		}
		b.WriteByte(c)
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func excused(lines []string, line int) bool {
	for _, n := range []int{line - 1, line} {
		if n < 1 || n > len(lines) {
			continue
		}
		text := lines[n-1]
		i := strings.Index(text, "sqlc-ok:")
		if i < 0 {
			continue
		}
		reason := strings.TrimSpace(strings.TrimSuffix(text[i+len("sqlc-ok:"):], "*/"))
		if reason != "" {
			return true
		}
	}
	return false
}

func hashSQL(text string) string {
	sum := fnv.New64a()
	_, _ = sum.Write([]byte(text))
	return fmt.Sprintf("%x", sum.Sum64())
}

func readBaseline(path string) (map[string]struct{}, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]struct{}{}, nil
		}
		return nil, err
	}
	out := map[string]struct{}{}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out[line] = struct{}{}
	}
	return out, nil
}
