package templates

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/stitch"
)

func TestStitchCaptionPreviewRendersDatastarControlsAndPresetChoices(t *testing.T) {
	style := stitch.CaptionStyle{Font: "Anton", FontSize: 88, Color: "#ffffff", X: 540, Y: 1700, MaxLines: 2, ChunkWords: 2}
	component := StitchCaptionPreview("project-id", 7, false, []string{"Anton", "Oswald"}, []StitchCaptionPresetOption{{ID: "preset-id", Name: "Kino Shorts"}}, 1080, 1920, style, "caption-id")
	var rendered bytes.Buffer
	if err := component.Render(context.Background(), &rendered); err != nil {
		t.Fatal(err)
	}
	html := rendered.String()
	for _, want := range []string{
		`data-on:input__debounce.500ms`,
		`agentEditorContext.revision`,
		`/captions/dry-run`,
		`/captions/apply`,
		`/captions/preview`,
		`/captions/preset`,
		`id="stitch-caption-presets"`,
		`Kino Shorts`,
		`Save as preset`,
		`Available fonts`,
		`Previous caption cue`,
		`data-bind="caption.custom_style.shadow.dx"`,
		`data-bind="caption.custom_style.line_height"`,
		`id="stitch-caption-feedback"`,
		`id="caption-preview"`,
		`aria-live="polite"`,
		`data-class:is-selected=`,
		`caption-id`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("caption preview markup missing %q", want)
		}
	}
}

func TestStitchCaptionPreviewDesktopAndMobileHTMLFixtures(t *testing.T) {
	style := stitch.CaptionStyle{Font: "Anton", FontSize: 88, Color: "#ffffff", OutlineColor: "#111111", OutlineWidth: 3, X: 960, Y: 940, MaxLines: 2, ChunkWords: 2, WordHighlight: true, HighlightMode: "box", HighlightBG: "#ffe600"}
	for _, fixture := range []struct {
		name string
	}{
		{name: "desktop"},
		{name: "mobile"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			var rendered bytes.Buffer
			component := StitchCaptionPreview("project-id", 9, false, []string{"Anton", "Oswald", "Montserrat", "Tomorrow", "UnifrakturCook", "Bebas Neue"}, []StitchCaptionPresetOption{{ID: "kino", Name: "Kino Shorts"}, {ID: "bold", Name: "Bold Captions"}}, 1080, 1920, style, "caption-id")
			if err := component.Render(context.Background(), &rendered); err != nil {
				t.Fatal(err)
			}
			if fixtureDir := os.Getenv("CAPTION_PREVIEW_FIXTURE_DIR"); fixtureDir != "" {
				fixtureDir, err := filepath.Abs(fixtureDir)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(fixtureDir, 0o755); err != nil {
					t.Fatal(err)
				}
				repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
				if err != nil {
					t.Fatal(err)
				}
				assetsDir := filepath.Join(fixtureDir, "assets")
				if err := os.MkdirAll(assetsDir, 0o755); err != nil {
					t.Fatal(err)
				}
				for _, asset := range []struct{ src, dst string }{
					{filepath.Join(repoRoot, "static", "dist", "main.css"), filepath.Join(assetsDir, "main.css")},
					{filepath.Join(repoRoot, "static", "css", "stitch-workspace.css"), filepath.Join(assetsDir, "stitch-workspace.css")},
				} {
					data, err := os.ReadFile(asset.src)
					if err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(asset.dst, data, 0o644); err != nil {
						t.Fatal(err)
					}
				}
				page := "<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width, initial-scale=1\"><link rel=\"stylesheet\" href=\"assets/main.css\"><link rel=\"stylesheet\" href=\"assets/stitch-workspace.css\"></head><body class=\"bg-black text-white font-sans\"><main class=\"stitch-workspace\" style=\"--rw-canvas:#090909;--rw-surface:#151515;--rw-raised:#222;--rw-field:#242424;--rw-line:#555;--rw-ink:#fff;--rw-muted:#aaa;--rw-accent:#fff;--rw-accent-soft:#222\" data-fixture-viewport=\"" + fixture.name + "\">" + rendered.String() + "</main></body></html>"
				if err := os.WriteFile(filepath.Join(fixtureDir, "caption-preview-"+fixture.name+".html"), []byte(page), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			for _, want := range []string{`class="stitch-caption-style-grid"`, `data-bind="caption.custom_style.x"`, `data-bind="caption.custom_style.y"`, `data-text="$time_seconds"`, `Kino Shorts`, `Bold Captions`, `Montserrat`, `aspect-ratio:1080 / 1920`} {
				if !strings.Contains(rendered.String(), want) {
					t.Errorf("%s HTML missing %q", fixture.name, want)
				}
			}
		})
	}
	css, err := os.ReadFile(filepath.Join("..", "..", "..", "static", "css", "stitch-workspace.css"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{".stitch-caption-style-grid {", "grid-template-columns: repeat(2, minmax(0, 1fr));", "@media (max-width: 560px)", "grid-template-columns: minmax(0, 1fr);"} {
		if !strings.Contains(string(css), want) {
			t.Errorf("responsive stylesheet missing %q", want)
		}
	}
}

func TestStitchCaptionPreviewNotesPictureLookOrder(t *testing.T) {
	style := stitch.CaptionStyle{Font: "Anton", FontSize: 56, Color: "#ffffff", X: 960, Y: 940}
	var rendered bytes.Buffer
	component := StitchCaptionPreview("project-id", 4, false, []string{"Anton"}, nil, 1920, 1080, style, "")
	if err := component.Render(context.Background(), &rendered); err != nil {
		t.Fatal(err)
	}
	html := rendered.String()
	for _, want := range []string{
		`data-caption-style-sample`,
		`data-caption-preview-stale`,
		"Captions burn after the picture look",
		"Image overlays stay in color",
		"Local style sample is an approximation",
		"Caption preview is behind the saved document.",
		`data-on:input__debounce.500ms`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("caption look note missing %q", want)
		}
	}
}

func TestStitchCaptionPreviewExplainsUnsupportedLandscapeCanvas(t *testing.T) {
	style := stitch.CaptionStyle{Font: "Anton", FontSize: 56, X: 960, Y: 940}
	var rendered bytes.Buffer
	component := StitchCaptionPreview("project-id", 9, false, []string{"Anton"}, nil, 1920, 1080, style, "caption-id")
	if err := component.Render(context.Background(), &rendered); err != nil {
		t.Fatal(err)
	}
	html := rendered.String()
	if !strings.Contains(html, "requires a portrait canvas") || !strings.Contains(html, `disabled`) {
		t.Fatalf("unsupported landscape canvas did not explain and disable style controls: %s", html)
	}
}

func TestStitchCaptionPreviewFeedbackKeepsPatchTargets(t *testing.T) {
	var rendered bytes.Buffer
	if err := StitchCaptionPreviewFeedback("Preview ready", 8, []string{"caption-a"}).Render(context.Background(), &rendered); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rendered.String(), `id="stitch-caption-feedback"`) || !strings.Contains(rendered.String(), "caption-a") {
		t.Fatalf("feedback patch target or changed IDs missing: %s", rendered.String())
	}
}
