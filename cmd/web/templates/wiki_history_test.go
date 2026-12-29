package templates

import (
	"bytes"
	"context"
	"html"
	"regexp"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/wiki"
)

func TestWikiHistoryColorsDiffLinesAndEscapesText(t *testing.T) {
	diff := "--- a\n+++ b\n@@ -1 +1 @@\n-old <script>x</script>  \n+new <img src=x onerror=alert(1)>  \n--- removed heading\n+++ added heading\n context  "
	page := wiki.Page{Tree: "clipping", Slug: "pitfalls", Title: "Pitfalls"}
	revs := []wiki.Revision{{Revision: 2, Summary: "Update", ActorKind: "user", ActorID: "tester", Diff: diff}}
	var out bytes.Buffer
	if err := WikiHistory("admin", page, revs, WikiNav{}).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	rendered := out.String()
	for _, want := range []string{
		`class="text-white/50">--- a`,
		`class="text-white/50">+++ b`,
		`class="text-sky-300">@@ -1 +1 @@`,
		`class="text-rose-300">-old &lt;script&gt;x&lt;/script&gt;`,
		`class="text-emerald-300">+new &lt;img src=x onerror=alert(1)&gt;`,
		`class="text-rose-300">--- removed heading`,
		`class="text-emerald-300">+++ added heading`,
		`aria-label="Revision diff"`,
	} {
		if !strings.Contains(rendered, want) {
			t.Errorf("history output missing %q", want)
		}
	}
	if strings.Contains(rendered, "<script>x</script>") || strings.Contains(rendered, "<img src=x onerror=alert(1)>") {
		t.Fatal("diff text was rendered as HTML")
	}
	preStart := strings.Index(rendered, "<pre ")
	if preStart < 0 {
		t.Fatal("history output has no diff preformatted block")
	}
	preStart += strings.Index(rendered[preStart:], ">") + 1
	preEnd := strings.Index(rendered[preStart:], "</pre>")
	if preEnd < 0 {
		t.Fatal("diff preformatted block was not closed")
	}
	inner := rendered[preStart : preStart+preEnd]
	plain := regexp.MustCompile(`<span class="[^"]*">|</span>`).ReplaceAllString(inner, "")
	if got := html.UnescapeString(plain); got != diff {
		t.Fatalf("rendered diff text changed whitespace or markers\n got: %q\nwant: %q", got, diff)
	}
}
