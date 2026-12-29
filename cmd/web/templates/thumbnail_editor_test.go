package templates

import (
	"bytes"
	"context"
	"html"
	"regexp"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/cmd/web/ctxkeys"
	"thirdcoast.systems/rewind/internal/thumbview"
)

func TestThumbnailAddLayerButtonsUseAbsoluteURLs(t *testing.T) {
	projectID := "cdb19886-3957-574e-8a8c-bbbad390e460"
	loaded := thumbview.Editor{
		ProjectID:   projectID,
		ThumbnailID: "thumb-1",
		Width:       1280,
		Height:      720,
		AddLayerURL: "/stitch/thumbnails/thumb-1/layers",
		CreateURL:   "/stitch/projects/" + projectID + "/thumbnails",
	}
	body := renderThumbnailEditor(t, loaded)
	plain := html.UnescapeString(body)
	for _, kind := range []string{"frame", "text", "bar"} {
		want := "@post('/stitch/thumbnails/thumb-1/layers?type=" + kind + "', {retry:'never'})"
		if !strings.Contains(plain, want) {
			t.Errorf("loaded editor missing %s", want)
		}
	}
	if !strings.Contains(body, "/stitch/thumbnails/") || !strings.Contains(body, "type=frame") {
		t.Fatal("loaded frame button is missing the thumbnail layers URL")
	}
	if strings.Contains(plain, "@post('?type=") {
		t.Fatal("loaded editor still posts a relative ?type= URL")
	}

	empty := thumbview.Editor{ProjectID: projectID, Width: 1280, Height: 720}
	body = renderThumbnailEditor(t, empty)
	plain = html.UnescapeString(body)
	for _, kind := range []string{"frame", "text", "bar"} {
		want := "/stitch/projects/" + projectID + "/thumbnails?layer=" + kind
		if !strings.Contains(body, want) || !strings.Contains(plain, "@post('"+want+"', {retry:'never'})") {
			t.Errorf("empty editor missing absolute %s", want)
		}
	}
	if strings.Contains(plain, "@post('?type=") || strings.Contains(body, "?type=frame") {
		t.Fatal("empty editor posted a relative or type= layer URL")
	}

	withCreate := empty
	withCreate.CreateURL = "/stitch/projects/" + projectID + "/thumbnails"
	body = renderThumbnailEditor(t, withCreate)
	plain = html.UnescapeString(body)
	if !strings.Contains(body, "/stitch/projects/"+projectID+"/thumbnails?layer=frame") {
		t.Fatal("create URL was not used for the unloaded frame button")
	}
	if strings.Contains(plain, "@post('?type=") {
		t.Fatal("create URL editor still posts a relative ?type= URL")
	}
}

func TestThumbnailEditorLightShellSinglePrimary(t *testing.T) {
	ctx := context.WithValue(context.Background(), ctxkeys.InterfacePreferences, map[string]any{
		"theme": "mono", "color_mode": "light",
	})
	ctx = context.WithValue(ctx, ctxkeys.AccessLevel, "unauthenticated")
	data := thumbview.Editor{
		ProjectID:     "cdb19886-3957-574e-8a8c-bbbad390e460",
		ThumbnailID:   "thumb-1",
		Name:          "Kino",
		SizePreset:    "short",
		Width:         1080,
		Height:        1920,
		RenderURL:     "/stitch/thumbnails/thumb-1/render",
		HistoryURL:    "/stitch/thumbnails/thumb-1/history",
		RepairURL:     "/stitch/thumbnails/thumb-1/repair",
		StyleURL:      "/stitch/thumbnails/thumb-1/style",
		SuggestURL:    "/stitch/thumbnails/thumb-1/suggest",
		UndoURL:       "/stitch/thumbnails/thumb-1/undo",
		RedoURL:       "/stitch/thumbnails/thumb-1/redo",
		ImportURL:     "/stitch/thumbnails/thumb-1/import",
		RetryURL:      "/stitch/thumbnails/thumb-1/retry",
		SetProjectURL: "/stitch/projects/cdb19886-3957-574e-8a8c-bbbad390e460/thumbnail",
		AddLayerURL:   "/stitch/thumbnails/thumb-1/layers",
		Assets: []thumbview.Asset{{
			Name: "short.jpg", Width: 1080, Height: 1920, Status: "rendered", CanSet: true,
		}},
	}
	var rendered bytes.Buffer
	if err := ThumbnailEditorPage("", data).Render(ctx, &rendered); err != nil {
		t.Fatal(err)
	}
	body := rendered.String()
	for _, want := range []string{
		`id="page-content"`,
		`data-color-mode="light"`,
		`data-theme="mono"`,
		`class="thumb-editor bg-canvas text-ink"`,
		"var(--rw-canvas)",
		"var(--rw-surface)",
		"var(--rw-ink)",
		"var(--rw-accent)",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("light page shell missing %s", want)
		}
	}
	for _, dark := range []string{"#050505", "#0c0c0c", "#f7f7f7", "thumb-primary"} {
		if strings.Contains(body, dark) {
			t.Errorf("thumbnail page still includes dark theme marker %s", dark)
		}
	}
	buttons := regexp.MustCompile(`<button\b[^>]*>[\s\S]*?</button>`).FindAllString(body, -1)
	primary := 0
	for _, button := range buttons {
		class := buttonClass(button)
		if !strings.Contains(class, "thumb-button") {
			continue
		}
		isPrimary := strings.Contains(class, "btn-primary")
		isSecondary := strings.Contains(class, "btn-secondary")
		if isPrimary == isSecondary {
			t.Errorf("thumb action must be exactly one of primary or secondary: %s", button)
		}
		if isPrimary {
			primary++
			if !strings.Contains(button, "Render JPEG") {
				t.Errorf("primary button is not Render: %s", button)
			}
		}
	}
	if primary != 1 {
		t.Fatalf("primary buttons = %d, want 1", primary)
	}
	for _, label := range []string{"History", "Repair safe zone…", "Frame", "Text", "Bar", "Suggest frames", "Undo", "Redo", "Save as preset", "Reset", "Import spec", "Set as project thumbnail"} {
		if !strings.Contains(body, label) {
			t.Errorf("missing secondary action %s", label)
		}
	}
	for _, label := range []string{"Frame", "Text", "Bar"} {
		found := false
		for _, button := range buttons {
			if strings.Contains(button, "fa-plus") && strings.Contains(button, label+"</button>") {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("%s action is missing its Font Awesome icon", label)
		}
	}
}

func TestPinnedCoverDoesNotOfferRender(t *testing.T) {
	data := thumbview.Editor{
		ProjectID:       "cdb19886-3957-574e-8a8c-bbbad390e460",
		ThumbnailID:     "thumb-1",
		Name:            "Kino",
		Width:           1280,
		Height:          720,
		RenderURL:       "/stitch/thumbnails/thumb-1/render",
		HistoryURL:      "/stitch/thumbnails/thumb-1/history",
		PinnedCoverStub: true,
		PinnedCoverURL:  "/stitch/thumbnails/thumb-1/assets/asset-1",
	}
	body := html.UnescapeString(renderThumbnailEditor(t, data))
	if strings.Contains(body, "Render JPEG") {
		t.Fatal("placeholder document still offers Render JPEG")
	}
	if !strings.Contains(body, "Cover is pinned") || !strings.Contains(body, `id="thumb-pinned-cover"`) {
		t.Fatal("pinned cover card missing")
	}
	if !strings.Contains(body, data.PinnedCoverURL) {
		t.Fatal("pinned cover image missing")
	}
}

func buttonClass(tag string) string {
	if m := regexp.MustCompile(`class="([^"]*)"`).FindStringSubmatch(tag); len(m) == 2 {
		return m[1]
	}
	return ""
}

func renderThumbnailEditor(t *testing.T, data thumbview.Editor) string {
	t.Helper()
	var rendered bytes.Buffer
	if err := ThumbnailEditor(data).Render(context.Background(), &rendered); err != nil {
		t.Fatal(err)
	}
	return rendered.String()
}

func TestThumbnailLayerControlsNameTheirTarget(t *testing.T) {
	for _, layer := range []thumbview.Layer{{Index: 2, Type: "text", Text: "Episode", Selected: true}, {}} {
		var out bytes.Buffer
		if err := ThumbnailLayerRow(thumbview.Editor{}, layer).Render(context.Background(), &out); err != nil {
			t.Fatal(err)
		}
		label := thumbnailLayerLabel(layer)
		for _, want := range []string{"Select layer", "Move layer up, layer", "Delete layer, layer", "Lock layer", "data-attr:aria-pressed", label} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("layer control missing %q", want)
			}
		}
	}
}
