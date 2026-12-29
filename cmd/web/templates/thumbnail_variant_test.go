package templates

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestThumbnailEditorVariantsBCInSource(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	body, err := os.ReadFile(filepath.Join(filepath.Dir(file), "thumbnail_editor.templ"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	for _, want := range []string{
		`projectVariantPair(data, "A")`,
		`projectVariantPair(data, "B")`,
		`projectVariantPair(data, "C")`,
		"<summary>Variant B</summary>",
		"<summary>Variant C</summary>",
		"clear=1&variant=%s",
		"Set as project thumbnail",
		"Clear",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("thumbnail_editor.templ missing %s", want)
		}
	}
	if strings.Contains(src, `<details class="thumb-variant-disclosure" open`) {
		t.Fatal("variant B and C disclosures must stay collapsed")
	}
}
