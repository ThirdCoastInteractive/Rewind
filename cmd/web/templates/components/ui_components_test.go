package components

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/a-h/templ"
)

func TestUIComponentFixtureRendersCompactStatesAndPendingBehavior(t *testing.T) {
	var out strings.Builder
	if err := UIComponentFixture().Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	if path := os.Getenv("REWIND_UI_COMPONENT_FIXTURE"); path != "" {
		document := "<!doctype html><html lang=\"en\" data-theme=\"dark\" data-color-mode=\"dark\"><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width, initial-scale=1\"><link rel=\"stylesheet\" href=\"/static/dist/fontawesome/all.min.css\"><link rel=\"stylesheet\" href=\"/static/dist/main.css\"><script type=\"module\" src=\"/static/dist/datastar.js\"></script></head><body class=\"flex flex-col min-h-screen bg-black text-white font-sans\" style=\"margin:0\"><main id=\"page-content\" class=\"flex-1 min-h-0 flex flex-col\" style=\"width:100%;max-width:320px;box-sizing:border-box;padding:16px\">" + html + "</main></body></html>"
		if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
			t.Fatalf("write UI fixture: %v", err)
		}
	}
	for _, want := range []string{
		">Queued</span>",
		">File deleted after confirmed upload</span>",
		"aria-valuenow=\"42\"",
		"data-indicator:saving",
		"data-indicator:form-saving",
		"data-attr:disabled=\"$saving\"",
		"data-attr:disabled=\"$formSaving\"",
		"data-show=\"$saving\"",
		"data-show=\"!$saving\"",
		"data-on:click=\"@post(&#39;/save&#39;)\"",
		"data-on:submit__prevent=\"@post(&#39;/form-save&#39;)\"",
		"id=\"queue-note-error\"",
		"aria-invalid=\"true\"",
		"aria-describedby=\"queue-note-error\"",
		"aria-level=\"2\"",
		"aria-selected=\"true\"",
		"id=\"queue-sort-help\"",
		"aria-describedby=\"queue-notify-help\"",
		"role=\"tablist\"",
		"id=\"fixture-overview-tab\"",
		"aria-disabled=\"true\"",
		"aria-label=\"Dismiss filter\"",
		"role=\"tablist\" aria-label=\"Fixture tabs\"",
		"id=\"queue-notify\"",
		"<dialog",
		"id=\"job-details-title\"",
		"Portrait render with a deliberately long title",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("rendered fixture missing %q in %s", want, html)
		}
	}
	if strings.Contains(html, "data-success") || strings.Contains(html, "Saved!") {
		t.Fatalf("fixture should not invent a success state: %s", html)
	}
	if strings.Contains(html, `data-testid="disabled-link" href=`) || strings.Contains(html, `data-on:click="window.location`) {
		t.Fatal("disabled link must not navigate or retain click behavior")
	}
}

func TestUIComponentHelpersClampProgressAndTreeLevels(t *testing.T) {
	if got := uiProgressPercent(125, 100); got != 100 {
		t.Fatalf("uiProgressPercent(125, 100) = %d", got)
	}
	if got := uiProgressPercent(-1, 0); got != 0 {
		t.Fatalf("uiProgressPercent(-1, 0) = %d", got)
	}
	if got := uiTreeLevel(0); got != 1 {
		t.Fatalf("uiTreeLevel(0) = %d", got)
	}
	if got := uiStatusTone("untrusted"); got != "neutral" {
		t.Fatalf("uiStatusTone(untrusted) = %q", got)
	}
}

func TestFontSelectPreservesSavedFontAndSelection(t *testing.T) {
	var out strings.Builder
	err := FontSelect(FieldOptions{ID: "caption-font", Label: "Caption font", Help: "Saved project typeface."}, "caption_font", []string{"Tomorrow", "Inter"}, "Removed Family", "Use caption styles", nil).Render(context.Background(), &out)
	if err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{`for="caption-font"`, `aria-describedby="caption-font-help"`, `value="Removed Family" selected`, "Removed Family (saved value)", `value="Tomorrow"`} {
		if !strings.Contains(html, want) {
			t.Errorf("font select missing %q in %s", want, html)
		}
	}
}

func TestOptionSelectKeepsSavedEnumAndCurrentDefault(t *testing.T) {
	var out strings.Builder
	err := OptionSelect(FieldOptions{ID: "video-format", Label: "Video format"}, "format", []SelectOption{{Value: "mp4", Label: "MP4"}, {Value: "webm", Label: "WebM"}}, "legacy", "Use project default", nil).Render(context.Background(), &out)
	if err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{`value="legacy" selected`, "legacy (saved value)", `value="mp4"`, "Use project default"} {
		if !strings.Contains(html, want) {
			t.Errorf("option select missing %q in %s", want, html)
		}
	}
	var defaultOut strings.Builder
	if err := OptionSelect(FieldOptions{ID: "caption-mode", Label: "Captions"}, "caption_mode", []SelectOption{{Value: "none", Label: "None"}}, "", "Use project setting", nil).Render(context.Background(), &defaultOut); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(defaultOut.String(), `value="" selected`) {
		t.Fatalf("empty project default should remain selected: %s", defaultOut.String())
	}
}

func TestFieldControlAttrsKeepExplicitIDRelationshipsAndStaticDisabled(t *testing.T) {
	field := FieldOptions{ID: "default-id", Label: "Note", Error: "Required"}
	attrs := templ.Attributes{"id": "custom-id", "disabled": true}
	resolved := withFieldID(field, "note", attrs)
	controlAttrs := resolved.ControlAttrs("note", "form-input", attrs)
	if resolved.ID != "custom-id" {
		t.Fatalf("resolved field ID = %q, want custom-id", resolved.ID)
	}
	if got := controlAttrs["aria-describedby"]; got != "custom-id-error" {
		t.Fatalf("aria-describedby = %v, want custom-id-error", got)
	}
	if got := fieldInputAttrs(FieldOptions{Value: "saved"}, "note", templ.Attributes{})["value"]; got != "saved" {
		t.Fatalf("fallback input value = %v, want saved", got)
	}
	if got := fieldInputAttrs(FieldOptions{Value: "saved"}, "note", templ.Attributes{"value": "caller"})["value"]; got != "caller" {
		t.Fatalf("explicit input value = %v, want caller", got)
	}
	if got := uiTabIndex(false); got != "0" {
		t.Fatalf("unselected tab tabindex = %q, want keyboard reachable tab stop", got)
	}
	buttonAttrs := buttonAttributes(ButtonOptions{PendingSignal: "saving"}, templ.Attributes{"disabled": true}, true)
	if got := buttonAttrs["data-attr:disabled"]; got != "$saving || true" {
		t.Fatalf("pending disabled expression = %v, want static disabled preserved", got)
	}
	if got := dataStarIndicatorAttribute("formSaving"); got != "data-indicator:form-saving" {
		t.Fatalf("indicator attribute = %q, want kebab-case signal mapping", got)
	}
}
