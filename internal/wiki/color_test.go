package wiki

import (
	"strings"
	"testing"
)

func TestPaintPersonSwatchesMarksLinkedPersonPages(t *testing.T) {
	src := `<p>See <a href="/wiki/creator/ben-avery">Ben</a> and <a href="/wiki/topic/pizza">pizza</a>.</p>`
	got := PaintPersonSwatches(src, map[string]string{
		"creator/ben-avery": "#aabbcc",
		"topic/pizza":       "red",
	})
	if !strings.Contains(got, `background:#aabbcc`) || !strings.Contains(got, `>Ben</a>`) {
		t.Fatalf("person link %s", got)
	}
	if strings.Contains(got, "background:red") || strings.Count(got, "background:#aabbcc") != 1 {
		t.Fatalf("swatches %s", got)
	}
	if !strings.Contains(got, `href="/wiki/topic/pizza"`) {
		t.Fatalf("plain link dropped %s", got)
	}
	nested := PaintPersonSwatches(`<a href="/wiki/creator/show/night">Night</a>`, map[string]string{"creator/show/night": "#010203"})
	if !strings.Contains(nested, "background:#010203") || !strings.Contains(nested, ">Night</a>") {
		t.Fatalf("nested slug %s", nested)
	}
	if PaintPersonSwatches(src, nil) != src {
		t.Fatal("nil colors changed the html")
	}
}
