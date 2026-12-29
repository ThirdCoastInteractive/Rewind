package templates

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestStitchSettingsAndOverlayControlsUseScalarServerForms(t *testing.T) {
	snapshot := stitch.Snapshot{Revision: 12, Document: stitch.Document{
		Settings: stitch.Settings{Quality: "high", Format: "mp4", CaptionMode: "burn", CaptionFont: "Tomorrow", Censor: &censor.Options{Enabled: true, Mode: "tone", Mask: "asterisks", PadMS: 50, ToneHz: 1200}},
		Captions: []stitch.Caption{{ID: "cap-1", Text: "hello", Style: stitch.CaptionStyle{Font: "Tomorrow", Animation: "bounce", Color: "#ffffff", FontSize: 48, WordHighlight: true, SafeArea: true}}},
		Overlays: []stitch.Overlay{{ID: "ov-1", Kind: "text", Text: "Title", StartUS: 0, EndUS: 1_000_000, X: .1, Y: .2, Width: .3, Height: .1, Opacity: 1, Visible: true, Color: "#ffffff", Background: "#000000", Font: "Tomorrow", FontSize: 48}},
	}}
	for _, tc := range []struct {
		name      string
		component templComponent
		wants     []string
	}{
		{name: "settings", component: func(w *bytes.Buffer) error {
			return StitchSettingsFragment("project-1", snapshot, nil, nil, `{"enabled":true,"mode":"tone"}`, false).Render(context.Background(), w)
		}, wants: []string{"id=\"stitch-settings-content\"", "name=\"action\" value=\"set_settings\"", "name=\"look_preset\"", "name=\"look_extra\"", "id=\"stitch-look-recipes\"", "name=\"censor_allow\"", "name=\"caption_font\"", "Tomorrow (saved value)", "name=\"style_font_size\"", "name=\"style_font\"", "value=\"bounce\" selected", "id=\"stitch-caption-style-cap-1\""}},
		{name: "overlays", component: func(w *bytes.Buffer) error {
			return StitchOverlayEditor("project-1", snapshot.Revision, snapshot.Document, "ov-1", false, 0, 0).Render(context.Background(), w)
		}, wants: []string{"id=\"stitch-overlay-editor\"", "name=\"action\" value=\"upsert_overlay\"", "name=\"target_id\" value=\"ov-1\"", "name=\"text\" value=\"Title\"", "name=\"start_seconds\" type=\"number\"", "value=\"0.000000\"", "name=\"x_percent\"", "value=\"0.005208\"", "value=\"0.018519\"", "value=\"0.015625\"", "value=\"0.009259\"", "name=\"opacity_percent\""}},
		{name: "youtube", component: func(w *bytes.Buffer) error {
			return StitchYouTubeMetadata("project-1", stitch.Snapshot{Description: "Description", Tags: []string{"one", "two"}, Playlist: "Playlist", Chapters: []stitch.YouTubeChapter{{Title: "Start", StartSeconds: 0}}}, false).Render(context.Background(), w)
		}, wants: []string{"id=\"stitch-youtube-metadata\"", "name=\"description\"", "Description", "one\ntwo", "name=\"playlist\"", "00:00 Start"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output bytes.Buffer
			if err := tc.component(&output); err != nil {
				t.Fatal(err)
			}
			markup := output.String()
			for _, want := range tc.wants {
				if !strings.Contains(markup, want) {
					t.Errorf("server markup missing %q", want)
				}
			}
			if strings.Contains(markup, "application/json") || strings.Contains(markup, "data-document") {
				t.Fatal("form must not serialize document state")
			}
		})
	}
}

func TestStitchLookSwatchesFollowSegmentOverride(t *testing.T) {
	short := stitch.PictureLook{Preset: "grayscale"}
	empty := stitch.PictureLook{}
	snapshot := stitch.Snapshot{Document: stitch.Document{
		Settings: stitch.Settings{Picture: &stitch.PictureLook{Preset: "punch"}},
		Segments: []stitch.Segment{
			{ID: "short", StartUS: 0, DurationUS: 4_800_000, Look: &short},
			{ID: "long", StartUS: 4_800_000, DurationUS: 3_000_000_000, Transition: &stitch.Transition{Kind: stitch.TransitionFadeBlack, DurationUS: 500_000}},
			{ID: "plain", StartUS: 3_004_800_000, DurationUS: 1_000_000, Look: &empty},
		},
	}}
	var output bytes.Buffer
	if err := StitchSettingsFragment("project-1", snapshot, nil, nil, "", false).Render(context.Background(), &output); err != nil {
		t.Fatal(err)
	}
	markup := output.String()
	punch := strings.Index(markup, `data-look-preset="punch"`)
	if punch < 0 {
		t.Fatal("punch swatch missing")
	}
	snippet := markup[punch:min(len(markup), punch+220)]
	if !strings.Contains(snippet, `aria-pressed="true"`) || !strings.Contains(markup, "filter:contrast(1.120) saturate(1.100)") {
		t.Fatalf("punch swatch was not selected or approximated: %s", snippet)
	}
	for _, want := range []string{
		`id="stitch-look-document"`,
		`"preset":"punch"`,
		`"id":"short"`,
		`"inherit":false`,
		`"preset":"grayscale"`,
		`"id":"long","inherit":true`,
		`"transition_kind":"fade_black"`,
		`"id":"plain"`,
		`"look":{}`,
		`title="Punch"`,
		`title="Grayscale"`,
	} {
		if !strings.Contains(markup, want) {
			t.Errorf("look preview markup missing %q", want)
		}
	}
}

func TestStitchSettingsIncludeSavedLook(t *testing.T) {
	snapshot := stitch.Snapshot{Document: stitch.Document{Settings: stitch.Settings{Picture: &stitch.PictureLook{Preset: "grayscale"}}}}
	var output bytes.Buffer
	if err := StitchSettingsFragment("project-1", snapshot, nil, nil, "", false).Render(context.Background(), &output); err != nil {
		t.Fatal(err)
	}
	markup := output.String()
	if !strings.Contains(markup, `id="stitch-look-document"`) || !strings.Contains(markup, `"preset":"grayscale"`) || !strings.Contains(markup, `value="grayscale" selected`) {
		t.Fatalf("grayscale look markup missing preview or selection: %s", markup)
	}
	if strings.Contains(markup, "look_extra") && strings.Contains(markup, "movie=") {
		t.Fatal("look markup included an unsafe chain example")
	}
}

func TestStitchOverlayFontPicker(t *testing.T) {
	doc := stitch.Document{Overlays: []stitch.Overlay{{ID: "old", Kind: "text", Font: "Anton"}}}
	var out bytes.Buffer
	if err := StitchOverlayEditor("project", 2, doc, "old", false, 1920, 1080).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	edit, create, found := strings.Cut(out.String(), "stitch-layer-create")
	if !found || !strings.Contains(create, `value="random" selected`) || !strings.Contains(create, `value="Bangers"`) {
		t.Fatal("new overlays should offer installed fonts and default to Random")
	}
	if !strings.Contains(edit, `value="Anton" selected`) || !strings.Contains(edit, `value="random"`) {
		t.Fatal("existing overlays should keep their family and offer Random")
	}
}

func TestStitchOverlayCreateAndReadonlyControls(t *testing.T) {
	var create bytes.Buffer
	if err := StitchOverlayEditor("project-1", 4, stitch.Document{}, "", false, 0, 0).Render(context.Background(), &create); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(create.String(), `data-on:input__debounce.500ms`) {
		t.Fatal("new layer form must wait for an explicit create submit")
	}
	if !strings.Contains(create.String(), `name="start_seconds"`) || !strings.Contains(create.String(), `name="width_percent"`) {
		t.Fatal("create form is missing human-scale time or geometry fields")
	}
	var readonly bytes.Buffer
	doc := stitch.Document{Overlays: []stitch.Overlay{{ID: "ov-2", Kind: "image", StartUS: 0, EndUS: 1_000_000, Width: .2, Height: .2, Opacity: 1}}}
	if err := StitchOverlayEditor("project-1", 4, doc, "ov-2", true, 0, 0).Render(context.Background(), &readonly); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(readonly.String(), `name="action" value="upsert_overlay"`) || strings.Contains(readonly.String(), `data-overlay-asset-upload`) {
		t.Fatal("read-only layer view must not render mutation or upload controls")
	}
	if !strings.Contains(readonly.String(), "No image attached") {
		t.Fatal("read-only image details should explain that no asset is attached")
	}
}

func TestOverlayGeometryPercentFollowsCanvas(t *testing.T) {
	overlay := stitch.Overlay{ID: "ov-px", Kind: "text", Text: "Title", StartUS: 0, EndUS: 1_000_000, X: 70, Y: 880, Width: 1780, Height: 130, Opacity: .8, Visible: true, Color: "#ffffff", Background: "#000000", Font: "Tomorrow", FontSize: 48}
	for _, tc := range []struct {
		name          string
		width, height int
		x, y, w, h    string
		summary       string
	}{
		{name: "1920x1080", width: 1920, height: 1080, x: "3.645833", y: "81.481481", w: "92.708333", h: "12.037037", summary: "X 3.6% · Y 81.5% · W 92.7% · H 12.0%"},
		{name: "1080x1920", width: 1080, height: 1920, x: "6.481481", y: "45.833333", w: "164.814815", h: "6.770833", summary: "X 6.5% · Y 45.8% · W 164.8% · H 6.8%"},
		{name: "100x100", width: 100, height: 100, x: "70.000000", y: "880.000000", w: "1780.000000", h: "130.000000", summary: "X 70.0% · Y 880.0% · W 1780.0% · H 130.0%"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := stitch.Document{Width: tc.width, Height: tc.height, Overlays: []stitch.Overlay{overlay}}
			var editable bytes.Buffer
			if err := StitchOverlayEditor("project-1", 3, doc, overlay.ID, false, tc.width, tc.height).Render(context.Background(), &editable); err != nil {
				t.Fatal(err)
			}
			markup := editable.String()
			for _, want := range []string{
				`name="x_percent" type="number" step="any" value="` + tc.x + `"`,
				`name="y_percent" type="number" step="any" value="` + tc.y + `"`,
				`name="width_percent" type="number" min="0" step="any" value="` + tc.w + `"`,
				`name="height_percent" type="number" min="0" step="any" value="` + tc.h + `"`,
				`name="opacity_percent" type="number" min="0" max="100" step="1" value="80"`,
			} {
				if !strings.Contains(markup, want) {
					t.Errorf("missing %s", want)
				}
			}
			if strings.Contains(markup, `value="7000`) || strings.Contains(markup, `name="x_percent" type="number" min="0" max="100"`) {
				t.Fatalf("position was scaled as a fraction or clamped to 100%%: %s", markup)
			}
			var readonly bytes.Buffer
			if err := StitchOverlayEditor("project-1", 3, doc, overlay.ID, true, tc.width, tc.height).Render(context.Background(), &readonly); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(readonly.String(), tc.summary) {
				t.Fatalf("read-only summary = %s, want %s", readonly.String(), tc.summary)
			}
		})
	}
}

type templComponent func(*bytes.Buffer) error
