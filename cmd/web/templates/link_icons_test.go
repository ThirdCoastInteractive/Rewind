package templates

import (
	"bytes"
	"strings"
	"testing"

	"github.com/a-h/templ"
)

func TestLinksRenderArrowAfterText(t *testing.T) {
	for _, tt := range []struct {
		label string
		page  templ.Component
	}{
		{"All changes", WikiHome("admin", WikiHomeView{})},
		{"Go to Settings to upload cookies", CookiesContent(nil)},
	} {
		t.Run(tt.label, func(t *testing.T) {
			var out bytes.Buffer
			if err := tt.page.Render(t.Context(), &out); err != nil {
				t.Fatal(err)
			}
			_, after, found := strings.Cut(out.String(), tt.label)
			link, _, closed := strings.Cut(after, "</a>")
			if !found || !closed || !strings.Contains(link, "fa-arrow-right") {
				t.Errorf("expected a rendered arrow after %q, got %q", tt.label, link)
			}
		})
	}
}
