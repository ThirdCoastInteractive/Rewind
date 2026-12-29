package templates

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/a-h/templ"
	"github.com/starfederation/datastar-go/datastar"
)

func TestVideoPlayableFragmentsCarryAuthoritativeAndVisibleDurations(t *testing.T) {
	render := func(component templ.Component) string {
		t.Helper()
		var out bytes.Buffer
		if err := component.Render(context.Background(), &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}

	openState := render(VideoPlayableState("video-1", 12.5, 0, true, true))
	if !strings.Contains(openState, `data-dvr="true"`) || !strings.Contains(openState, `id="video-playable-state"`) ||
		!strings.Contains(openState, `data-authoritative-duration="12.500"`) ||
		!strings.Contains(openState, `data-final-duration="0.000"`) {
		t.Fatalf("open-ingest state lacks playable duration: %s", openState)
	}
	closedState := render(VideoPlayableState("video-1", 12.5, 240, false, false))
	if !strings.Contains(closedState, `data-authoritative-duration="240.000"`) ||
		!strings.Contains(closedState, `data-final-duration="240.000"`) {
		t.Fatalf("closed-ingest state lacks final duration: %s", closedState)
	}
	metadata := render(VideoMetadataDuration(240, 240))
	if !strings.Contains(metadata, `id="video-metadata-duration"`) || !strings.Contains(metadata, `240`) {
		t.Fatalf("visible metadata fragment is missing its rendered duration: %s", metadata)
	}
}

func TestVideoPlayableBrowserFixture(t *testing.T) {
	target := os.Getenv("VIDEO_PLAYABLE_BROWSER_FIXTURE")
	if target == "" {
		t.Skip("run check-video-playable-browser to generate the browser fixture")
	}
	ctx := context.Background()
	var initialState, initialMetadata bytes.Buffer
	if err := VideoPlayableState("fixture-video", 12.5, 0, true, false).Render(ctx, &initialState); err != nil {
		t.Fatal(err)
	}
	if err := VideoMetadataDuration(12.5, 0).Render(ctx, &initialMetadata); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	sse := datastar.NewSSE(rec, httptest.NewRequest("GET", "/fixture/live", nil))
	if err := sse.PatchElementTempl(VideoPlayableState("fixture-video", 12.5, 240, false, false), datastar.WithSelectorID("video-playable-state")); err != nil {
		t.Fatal(err)
	}
	if err := sse.PatchElementTempl(VideoMetadataDuration(240, 240), datastar.WithSelectorID("video-metadata-duration")); err != nil {
		t.Fatal(err)
	}
	fixture := map[string]string{
		"initial_state":    initialState.String(),
		"initial_metadata": initialMetadata.String(),
		"closed_sse":       rec.Body.String(),
	}
	raw, err := json.Marshal(fixture)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(target, raw, 0600); err != nil {
		t.Fatal(err)
	}
}
