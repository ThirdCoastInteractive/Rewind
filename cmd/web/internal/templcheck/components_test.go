package templcheck

import (
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"testing"

	"github.com/a-h/templ/parser/v2"
	"github.com/a-h/templ/parser/v2/visitor"
)

// After plain text, templ can consume an entire @call as part of the text.
// Inspect only text nodes so valid calls, Datastar attributes, comments,
// scripts and styles are handled by the same grammar as templ generate.
var componentCall = regexp.MustCompile(`@[_\pL][_\pL\pN]*(?:\.[_\pL][_\pL\pN]*)*\(`)

type finding struct {
	line, column int
	call         string
}

func literalCalls(file *parser.TemplateFile) ([]finding, error) {
	var found []finding
	v := visitor.New()
	v.Text = func(text *parser.Text) error {
		for _, match := range componentCall.FindAllStringIndex(text.Value, -1) {
			start := text.Range.From
			found = append(found, finding{
				line:   int(start.Line) + 1,
				column: int(start.Col) + 1 + match[0],
				call:   text.Value[match[0] : match[1]-1],
			})
		}
		return nil
	}
	err := file.Visit(v)
	return found, err
}

func TestTemplateComponentCalls(t *testing.T) {
	t.Chdir("../../../..")
	checked := 0
	err := filepath.WalkDir("cmd/web/templates", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || filepath.Ext(path) != ".templ" {
			return nil
		}
		checked++
		file, err := parser.Parse(path)
		if err != nil {
			t.Errorf("%s: %v", path, err)
			return nil
		}
		calls, err := literalCalls(file)
		if err != nil {
			t.Errorf("%s: %v", path, err)
		}
		for _, call := range calls {
			t.Errorf("%s:%d:%d: %s renders as literal text. Put the component on its own line or use a string expression for intentional text.", path, call.line, call.column, call.call)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("no .templ files found")
	}
	t.Logf("checked %d templates", checked)
}

func TestLiteralCalls(t *testing.T) {
	file, err := parser.ParseString(`package example

templ Page() {
	@Layout() {
		<label>Speed @stitchLiveRateSelect()</label>
		if show {
			<a>All changes @components.Icon("arrow-right", "")</a>
		}
		// @Example()
		<button data-on:click="@post('/api')">
			Save
			@components.Icon("save", "")
		</button>
		<p>{ "@Example()" }</p>
		<p>All { count } @components.Icon("arrow-right", "")</p>
		<style>@media(max-width:600px) { p { color: red; } }</style>
		<script>const example = "@Example()";</script>
	}
}`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := literalCalls(file)
	if err != nil {
		t.Fatal(err)
	}
	want := []finding{{5, 16, "@stitchLiveRateSelect"}, {7, 19, "@components.Icon"}}
	if !slices.Equal(got, want) {
		t.Fatalf("literal calls = %v, want %v", got, want)
	}
}
